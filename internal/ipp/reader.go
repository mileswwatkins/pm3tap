package ipp

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log"
	"time"
)

// ErrTimeout is returned when the reader does not answer in time.
var ErrTimeout = errors.New("ipp: timeout")

// Reader drives a cVEND module over a serial line.
type Reader struct {
	port   io.ReadWriter
	frames chan Frame
	errs   chan error
	// err is the port's read error, once there is one: nothing more will
	// arrive, so every later wait returns it. Many callers ignore the error
	// of a single wait, and would otherwise swallow the only report of it.
	err error
	seq byte
	// backlog holds frames that arrived while waiting for something else.
	backlog []Frame
	// Trace, if set, receives every frame sent (out=true) or received.
	Trace func(out bool, f Frame)
	// card is the type of the last card report WaitForCard returned.
	card byte
	// restarted is set when the reader announces a startup outside Init.
	restarted bool
}

// Restarted reports (and clears) whether the reader has announced a
// startup since Init: it then comes back with its own default handlers
// and needs Init again.
func (r *Reader) Restarted() bool {
	v := r.restarted
	r.restarted = false
	return v
}

// NewReader starts a background goroutine reading frames from port.
func NewReader(port io.ReadWriter) *Reader {
	r := &Reader{port: port, frames: make(chan Frame, 64), errs: make(chan error, 1)}
	go r.readLoop()
	return r
}

func (r *Reader) readLoop() {
	var d Decoder
	buf := make([]byte, 512)
	for {
		n, err := r.port.Read(buf)
		if n > 0 {
			d.Write(buf[:n])
			for {
				f, ok := d.Next()
				if !ok {
					break
				}
				r.frames <- f
			}
		}
		if err != nil && err != io.EOF {
			r.errs <- err
			return
		}
	}
}

func (r *Reader) nextSeq() byte {
	r.seq++
	if r.seq == 0 {
		r.seq = 1
	}
	return r.seq
}

// Send writes a host-originated frame and returns its sequence number.
func (r *Reader) Send(typ byte, payload []byte) (byte, error) {
	f := Frame{Seq: r.nextSeq(), Type: typ, Payload: payload}
	if r.Trace != nil {
		r.Trace(true, f)
	}
	_, err := r.port.Write(Encode(f))
	return f.Seq, err
}

// next returns the next received frame (backlog first).
func (r *Reader) next(deadline time.Time) (Frame, error) {
	if len(r.backlog) > 0 {
		f := r.backlog[0]
		r.backlog = r.backlog[1:]
		return f, nil
	}
	if r.err != nil {
		return Frame{}, r.err
	}
	d := time.Until(deadline)
	if d <= 0 {
		return Frame{}, ErrTimeout
	}
	select {
	case f := <-r.frames:
		r.received(f)
		return f, nil
	case r.err = <-r.errs:
		return Frame{}, r.err
	case <-time.After(d):
		return Frame{}, ErrTimeout
	}
}

// received does the bookkeeping for a frame taken off the queue.
func (r *Reader) received(f Frame) {
	if r.Trace != nil {
		r.Trace(false, f)
	}
	if f.Type == MsgStartup {
		r.restarted = true
	}
}

// WaitFor returns the first frame accepted by match. Card-present events
// that don't match are kept for later callers; other frames are dropped.
func (r *Reader) WaitFor(timeout time.Duration, match func(Frame) bool) (Frame, error) {
	deadline := time.Now().Add(timeout)
	var skipped []Frame
	defer func() { r.backlog = append(skipped, r.backlog...) }()
	for {
		f, err := r.next(deadline)
		if err != nil {
			return Frame{}, err
		}
		if match(f) {
			return f, nil
		}
		if IsCardPresent(f) {
			skipped = append(skipped, f)
		}
	}
}

// Request sends a frame and waits for the reply addressed to it.
func (r *Reader) Request(typ byte, payload []byte, timeout time.Duration) (Frame, error) {
	seq, err := r.Send(typ, payload)
	if err != nil {
		return Frame{}, err
	}
	return r.WaitFor(timeout, func(f Frame) bool { return f.ReplyTo == seq })
}

// Drain discards any queued frames.
func (r *Reader) Drain() {
	r.backlog = nil
	for {
		select {
		case f := <-r.frames:
			r.received(f)
		default:
			return
		}
	}
}

// Init wakes the reader, clears stale card sessions and enables the given
// ProxCardFunction types (all others listed in disable are switched off).
// If the reader restarts meanwhile, which puts its default handlers back,
// or an enabled handler can't be set, it starts over, a few times.
func (r *Reader) Init(enable, disable []int) error {
	var err error
	for range 3 {
		if err = r.init(enable, disable); err == nil || r.err != nil {
			return err
		}
		log.Printf("reader setup: %v", err)
	}
	return err
}

var errRestarted = errors.New("reader restarted during setup")

func (r *Reader) init(enable, disable []int) error {
	// The reader may take up to ~60 s after power-on to come alive.
	if _, err := r.Send(MsgStatus, nil); err != nil {
		return err
	}
	if _, err := r.WaitFor(60*time.Second, func(f Frame) bool {
		return f.Type == MsgStatusReply || f.Type == MsgHeartbeat || f.Type == MsgStartup
	}); err != nil {
		return fmt.Errorf("reader not responding: %w", err)
	}
	r.AbortCard()
	if v, err := r.Request(MsgVersion, nil, 2*time.Second); err == nil {
		log.Printf("cVEND version reply: %x", v.Payload)
	}
	r.restarted = false // from here on, a startup undoes what is set below
	// Enabling a handler also sets up reader state that outlasts it being
	// disabled again, and some cards (an OMNY DESFire card, family iso:02)
	// are only detected with that state in place: after the reader resets
	// itself to its defaults, the ISO handler alone never sees them. So
	// every handler is switched on once before the unwanted ones go off.
	for _, fn := range disable {
		r.SetFunction(fn, true)
		if r.restarted {
			return errRestarted
		}
	}
	for _, fn := range disable {
		// Not fatal: at worst this handler keeps some cards to itself.
		if err := r.SetFunction(fn, false); err != nil {
			log.Printf("disable function %d: %v", fn, err)
		}
		if r.restarted {
			return errRestarted
		}
	}
	for _, fn := range enable {
		if err := r.SetFunction(fn, true); err != nil {
			return fmt.Errorf("enable function %d: %w", fn, err)
		}
	}
	// Drain before AbortCard, not after: AbortCard re-arms the reader, and
	// dropping the report of a card that is already there would leave the
	// reader waiting on it (see Release).
	r.Drain()
	r.AbortCard()
	if r.restarted {
		return errRestarted
	}
	return nil
}

// SetFunction enables or disables a ProxCardFunction type.
func (r *Reader) SetFunction(fn int, on bool) error {
	en := byte(0)
	if on {
		en = 1
	}
	_, err := r.Request(MsgProxCardFunc, []byte{byte(fn >> 8), byte(fn), 0x01, en}, 2*time.Second)
	return err
}

// AbortCard cancels any in-progress card session.
func (r *Reader) AbortCard() {
	r.Send(MsgAbortCard, nil)
	r.WaitFor(500*time.Millisecond, func(f Frame) bool { return f.Type == MsgISOCardRelease })
}

// Release tells the reader we are done with the current card and re-arms
// it for the next one. After an UnhandledCard the reader acknowledges
// CardRelease (in ~12 ms) but stays idle until it is also sent AbortCard;
// after an ISORead it doesn't acknowledge CardRelease at all, only the
// AbortCard. Each acknowledgement is waited for only where it comes.
func (r *Reader) Release() {
	r.Send(MsgCardRelease, nil)
	if r.card == MsgISORead {
		r.AbortCard()
	} else {
		// The acknowledgement comes after CardRelease here, and none
		// after AbortCard: waiting for one would only run out the timeout.
		r.WaitFor(200*time.Millisecond, func(f Frame) bool {
			return f.Type == MsgISOCardRelease || f.Type == MsgDESFireRemoved
		})
		r.Send(MsgAbortCard, nil)
	}
	// Don't Drain here: if the card is still on the reader it is reported
	// again straight away, and the reader waits until that report is
	// handled. Dropping it leaves the reader stuck.
}

// Ping sends a Status request (keeps the reader from sleeping).
func (r *Reader) Ping() { r.Send(MsgStatus, nil) }

// Buzzer beeps at freq Hz for ms milliseconds.
func (r *Reader) Buzzer(freq, ms uint16) {
	p := binary.BigEndian.AppendUint16(nil, freq)
	r.Send(MsgBuzzer, binary.BigEndian.AppendUint16(p, ms))
}

// LED bits.
const (
	LEDRow1     = 0x01
	LEDRow2     = 0x02
	LEDRow3     = 0x04
	LEDRow4     = 0x08
	LEDAmber    = 0x10
	LEDRed      = 0x20
	LEDNFCRight = 0x40
	LEDNFCLeft  = 0x80
	LEDAllGreen = LEDRow1 | LEDRow2 | LEDRow3 | LEDRow4
	LEDNFCLogo  = LEDNFCLeft | LEDNFCRight
)

// LEDs sets the front-panel LED bitmap.
func (r *Reader) LEDs(bits byte) { r.Send(MsgLED, []byte{0, 0, 0, bits}) }

// IsCardPresent reports whether f announces a newly presented card.
func IsCardPresent(f Frame) bool {
	switch f.Type {
	case MsgISORead, MsgDESFireRead, MsgUnhandledCard:
		return true
	case MsgUltralightReply:
		return f.ReplyTo == 0 && len(f.Payload) > 0 && f.Payload[0] == 0x00
	}
	return false
}

// WaitForCard blocks until a card is presented.
func (r *Reader) WaitForCard(timeout time.Duration) (Frame, error) {
	f, err := r.WaitFor(timeout, IsCardPresent)
	if err == nil {
		r.card = f.Type
	}
	return f, err
}

// APDUResult is the reader's answer to an APDUProx request.
type APDUResult struct {
	Status byte // reader status, 0x00 = OK
	SW     uint16
	Data   []byte
	Raw    []byte
}

// OK reports success (reader status 0 and SW 9000).
func (a APDUResult) OK() bool { return a.Status == 0 && a.SW == 0x9000 }

// APDUFormat is how an APDU is wrapped for the reader:
//
//	00 CLA INS P1 P2 Lc(2, BE) data mode Le
//
// Findings on hardware: Le must be 2 bytes (else "Invalid length"); mode
// 04 with Le 0100 is refused ("error 50"); mode 04 with Le 0000 works.
type APDUFormat struct {
	DataMode   byte // mode byte for commands with data
	DataLeLen  int  // Le bytes (0, 1 or 2) after the mode byte for those
	NoDataMode byte // mode byte for commands without data (Le is 2 bytes)
}

func (f APDUFormat) String() string {
	return fmt.Sprintf("data=%02x/le%d nodata=%02x", f.DataMode, f.DataLeLen, f.NoDataMode)
}

// DefaultAPDUFormat is the wrapping confirmed on hardware: mode 04 for
// commands with data, 01 for those without, Le always 2 bytes (00 00 for
// "up to 256"). The card must be given ~250 ms after it is reported before
// the first APDU, or the exchange fails on the RF side.
var DefaultAPDUFormat = APDUFormat{DataMode: 0x04, DataLeLen: 2, NoDataMode: 0x01}

// APDU sends an ISO 7816-4 command to an ISO-DEP card using
// DefaultAPDUFormat. le=0x100 means "up to 256" (encoded as 00 / 00 00).
func (r *Reader) APDU(cla, ins, p1, p2 byte, data []byte, le uint16) (APDUResult, error) {
	return r.APDUWith(DefaultAPDUFormat, cla, ins, p1, p2, data, le)
}

// APDUWith sends an APDU using the given wrapping.
func (r *Reader) APDUWith(ft APDUFormat, cla, ins, p1, p2 byte, data []byte, le uint16) (APDUResult, error) {
	p := []byte{0x00, cla, ins, p1, p2}
	p = binary.BigEndian.AppendUint16(p, uint16(len(data)))
	p = append(p, data...)
	if le == 0x100 {
		le = 0
	}
	if len(data) > 0 {
		p = append(p, ft.DataMode)
		switch ft.DataLeLen {
		case 1:
			p = append(p, byte(le))
		case 2:
			p = binary.BigEndian.AppendUint16(p, le)
		}
	} else {
		p = append(p, ft.NoDataMode)
		p = binary.BigEndian.AppendUint16(p, le)
	}
	f, err := r.Request(MsgAPDUProx, p, 3*time.Second)
	if err != nil {
		return APDUResult{}, err
	}
	if f.Type != MsgAPDUProxReply || len(f.Payload) < 5 {
		return APDUResult{Raw: f.Payload}, fmt.Errorf("unexpected APDU reply %v", f)
	}
	return APDUResult{
		Status: f.Payload[2],
		SW:     binary.BigEndian.Uint16(f.Payload[3:5]),
		Data:   f.Payload[5:],
		Raw:    f.Payload,
	}, nil
}

// DESFire sends a native DESFire command (command byte + parameters); the
// reader handles 0xAF frame chaining. On success the reply payload starts
// with 00 00 followed by the card's data.
func (r *Reader) DESFire(cmd []byte) (ok bool, data []byte, raw []byte, err error) {
	f, err := r.Request(MsgDESFireCmd, cmd, 3*time.Second)
	if err != nil {
		return false, nil, nil, err
	}
	if f.Type != MsgDESFireCmdReply || len(f.Payload) < 2 {
		return false, nil, f.Payload, fmt.Errorf("unexpected DESFire reply %v", f)
	}
	return f.Payload[0] == 0 && f.Payload[1] == 0, f.Payload[2:], f.Payload, nil
}
