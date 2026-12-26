package ipp

import (
	"errors"
	"io"
	"sync"
	"testing"
	"time"
)

// fakePort is a serial port with a simulated reader behind it: handle is
// called for every frame the host sends, and push queues frames for it.
type fakePort struct {
	mu     sync.Mutex
	dec    Decoder
	seq    byte
	in     chan []byte
	fail   chan error
	handle func(p *fakePort, req Frame)
}

func newFakePort(handle func(*fakePort, Frame)) *fakePort {
	return &fakePort{in: make(chan []byte, 256), fail: make(chan error, 1), handle: handle}
}

func (p *fakePort) push(typ, replyTo byte, payload []byte) {
	p.seq++
	p.in <- Encode(Frame{Seq: p.seq, ReplyTo: replyTo, Type: typ, Payload: payload})
}

func (p *fakePort) Read(b []byte) (int, error) {
	select {
	case d := <-p.in:
		return copy(b, d), nil
	case err := <-p.fail:
		return 0, err
	case <-time.After(5 * time.Millisecond):
		return 0, io.EOF // what the serial port does when idle
	}
}

func (p *fakePort) Write(b []byte) (int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.dec.Write(b)
	for {
		f, ok := p.dec.Next()
		if !ok {
			return len(b), nil
		}
		p.handle(p, f)
	}
}

// answer replies to the frames Init sends.
func answer(p *fakePort, req Frame) {
	switch req.Type {
	case MsgStatus:
		p.push(MsgStatusReply, req.Seq, []byte{0, 0})
	case MsgVersion:
		p.push(MsgLog, req.Seq, []byte{1})
	case MsgProxCardFunc:
		p.push(MsgProxCardFuncResp, req.Seq, []byte{0, 0})
	case MsgAbortCard:
		p.push(MsgISOCardRelease, 0, make([]byte, 12))
	}
}

// A read error must reach the main loop even if a caller that ignores
// errors (AbortCard here) sees it first.
func TestReadErrorIsSticky(t *testing.T) {
	p := newFakePort(func(*fakePort, Frame) {})
	r := NewReader(p)
	gone := errors.New("port gone")
	p.fail <- gone
	r.AbortCard()
	for range 2 {
		if _, err := r.WaitForCard(100 * time.Millisecond); err != gone {
			t.Fatalf("got %v, want the read error", err)
		}
	}
}

// A reader that restarts while its handlers are being set has its defaults
// back, so Init has to set them all again.
func TestInitStartsOverAfterRestart(t *testing.T) {
	on := map[byte]bool{}
	calls := 0
	p := newFakePort(func(p *fakePort, req Frame) {
		if req.Type == MsgProxCardFunc {
			calls++
			on[req.Payload[1]] = req.Payload[3] == 1
			if calls == 4 {
				on = map[byte]bool{2: true, 3: true}
				p.push(MsgStartup, 0, nil)
			}
		}
		answer(p, req)
	})
	r := NewReader(p)
	if err := r.Init([]int{6}, []int{2, 3}); err != nil {
		t.Fatal(err)
	}
	if !on[6] || on[2] || on[3] {
		t.Errorf("handlers on: %v, want only 6", on)
	}
	if r.Restarted() {
		t.Error("still marked as restarted")
	}
}

// A card on the reader is reported when the last AbortCard re-arms it: that
// report must survive Init.
func TestInitKeepsRestingCard(t *testing.T) {
	enabled := false
	p := newFakePort(func(p *fakePort, req Frame) {
		answer(p, req)
		if req.Type == MsgProxCardFunc && req.Payload[1] == 6 {
			enabled = true
		}
		if req.Type == MsgAbortCard && enabled {
			p.push(MsgISORead, 0, []byte{0x0C, 0x05, 0x12, 0x34, 0x56, 0x78, 0, 0, 0, 0, 0, 0})
		}
	})
	r := NewReader(p)
	if err := r.Init([]int{6}, []int{2}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.WaitForCard(200 * time.Millisecond); err != nil {
		t.Errorf("resting card not reported after Init: %v", err)
	}
}
