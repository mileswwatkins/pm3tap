package card

import (
	"bytes"
	"io"
	"slices"
	"testing"
	"time"

	"github.com/mileswwatkins/pm3tap/internal/ipp"
)

// fakeReader simulates a cVEND module: it answers requests via handle and
// can push unsolicited frames.
type fakeReader struct {
	toHost   *io.PipeWriter
	fromHost *io.PipeReader
	seq      byte
	handle   func(req ipp.Frame) (typ byte, payload []byte, ok bool)
}

func newFake(t *testing.T, handle func(ipp.Frame) (byte, []byte, bool)) (*ipp.Reader, *fakeReader) {
	hostR, devW := io.Pipe()
	devR, hostW := io.Pipe()
	f := &fakeReader{toHost: devW, fromHost: devR, handle: handle}
	go f.serve()
	t.Cleanup(func() { devW.Close(); hostW.Close() })
	return ipp.NewReader(struct {
		io.Reader
		io.Writer
	}{hostR, hostW}), f
}

func (f *fakeReader) push(typ, replyTo byte, payload []byte) {
	f.seq++
	f.toHost.Write(ipp.Encode(ipp.Frame{Seq: f.seq, ReplyTo: replyTo, Type: typ, Payload: payload}))
}

func (f *fakeReader) serve() {
	var d ipp.Decoder
	buf := make([]byte, 256)
	for {
		n, err := f.fromHost.Read(buf)
		if err != nil {
			return
		}
		d.Write(buf[:n])
		for {
			req, ok := d.Next()
			if !ok {
				break
			}
			if typ, p, ok := f.handle(req); ok {
				f.push(typ, req.Seq, p)
			}
		}
	}
}

func TestIdentifyDESFire(t *testing.T) {
	r, f := newFake(t, func(req ipp.Frame) (byte, []byte, bool) {
		if req.Type != ipp.MsgDESFireCmd {
			return 0, nil, false
		}
		switch req.Payload[0] {
		case 0x60: // GetVersion, as captured on real hardware
			return ipp.MsgDESFireCmdReply, []byte{0, 0, 4, 1, 1, 0x33, 0, 0x16, 5, 4, 1, 1, 3, 0, 0x16, 5,
				4, 0x8A, 0x6E, 0xF2, 0x9B, 0x14, 0x90, 0x20, 0x48, 0x73, 0x30, 0x30, 0x50, 0x22}, true
		case 0x5A:
			return ipp.MsgDESFireCmdReply, []byte{0, 0}, true
		case 0x6A: // two apps: 9011F2 and 000001, little-endian on the wire
			return ipp.MsgDESFireCmdReply, []byte{0, 0, 0xF2, 0x11, 0x90, 0x01, 0x00, 0x00}, true
		}
		return 0, nil, false
	})
	// A heartbeat arrives before the tap and must be ignored.
	go func() {
		f.push(ipp.MsgHeartbeat, 0, nil)
		f.push(ipp.MsgDESFireRead, 0, []byte{0x0C, 0, 0, 0, 0x04, 0x8A, 0x6E, 0xF2, 0x9B, 0x14, 0x90})
	}()
	ev, err := r.WaitForCard(time.Second)
	if err != nil {
		t.Fatal(err)
	}
	fp := Identify(r, ev, Options{})
	if fp.Family != FamilyDESFire || fp.UID != "048A6EF29B1490" {
		t.Errorf("family=%s uid=%s", fp.Family, fp.UID)
	}
	if !slices.Equal(fp.DESFireAIDs, []string{"9011F2", "000001"}) {
		t.Errorf("aids=%v notes=%v", fp.DESFireAIDs, fp.Notes)
	}
}

func TestIdentifyISOSelect(t *testing.T) {
	r, f := newFake(t, func(req ipp.Frame) (byte, []byte, bool) {
		if req.Type != ipp.MsgAPDUProx {
			return 0, nil, false
		}
		p := req.Payload
		// 00 CLA INS P1 P2 Lc(2) data mode Le(2)
		lc := int(p[5])<<8 | int(p[6])
		aid := p[7 : 7+lc]
		if p[2] == 0xA4 && string(aid) == string([]byte{0xD4, 0x10, 0, 0, 3, 0, 1}) {
			return ipp.MsgAPDUProxReply, []byte{0, 0, 0, 0x90, 0x00, 0x6F, 0x00}, true
		}
		return ipp.MsgAPDUProxReply, []byte{0, 0, 0, 0x6A, 0x82}, true
	})
	go f.push(ipp.MsgISORead, 0, []byte{0x01, 0x04, 0xDE, 0xAD, 0xBE, 0xEF, 0, 0, 0})
	ev, err := r.WaitForCard(time.Second)
	if err != nil {
		t.Fatal(err)
	}
	fp := Identify(r, ev, Options{})
	if fp.Family != "iso:01" || fp.UID != "DEADBEEF" {
		t.Errorf("family=%s uid=%s", fp.Family, fp.UID)
	}
	if !slices.Equal(fp.SelectAIDs, []string{AIDKSX6924}) {
		t.Errorf("select aids=%v notes=%v", fp.SelectAIDs, fp.Notes)
	}
}

func TestParseUnhandledClassic(t *testing.T) {
	var fp Fingerprint
	// The shape of a MIFARE Classic 1K report captured on the PM3 (UID made up).
	parseUnhandled(&fp, []byte{0x00, 0x06, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0x12, 0x34, 0x56, 0x78, 0x04, 0x00, 0x08})
	if fp.UID != "12345678" || fp.ATQA != "0004" || fp.SAK != "08" || fp.Family != FamilyMifareClassic {
		t.Errorf("%+v", fp)
	}
}

func TestISOReadTypeBNoUID(t *testing.T) {
	r, f := newFake(t, func(req ipp.Frame) (byte, []byte, bool) {
		if req.Type == ipp.MsgAPDUProx {
			return ipp.MsgAPDUProxReply, []byte{0, 0, 0x65, 0, 0}, true
		}
		return 0, nil, false
	})
	// A type-B card report, in the shape the reader sends.
	go f.push(ipp.MsgISORead, 0, []byte{0x04, 0x05, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0})
	ev, err := r.WaitForCard(time.Second)
	if err != nil {
		t.Fatal(err)
	}
	fp := Identify(r, ev, Options{})
	if fp.Family != "iso:04" || fp.UID != "" {
		t.Errorf("family=%s uid=%q", fp.Family, fp.UID)
	}
}

func TestISOUID(t *testing.T) {
	for _, c := range []struct {
		field []byte
		want  string
	}{
		{[]byte{0xDE, 0xAD, 0xBE, 0xEF, 0, 0, 0}, "DEADBEEF"},
		{[]byte{0x04, 0xA1, 0xB2, 0xC3, 0xD4, 0xE5, 0xF6}, "04A1B2C3D4E5F6"},
		// a 7-byte UID ending in 00 keeps all 7 bytes
		{[]byte{0x04, 0xA1, 0xB2, 0xC3, 0xD4, 0xE5, 0x00}, "04A1B2C3D4E500"},
	} {
		if got := hexUp(isoUID(c.field)); got != c.want {
			t.Errorf("isoUID(% X) = %s, want %s", c.field, got, c.want)
		}
	}
}

// An UnhandledCard ISO-DEP report has no ISO session, so Identify must not
// send it APDUs.
func TestIdentifyUnhandledISODEPNoAPDU(t *testing.T) {
	apdus := 0
	r, _ := newFake(t, func(req ipp.Frame) (byte, []byte, bool) {
		if req.Type == ipp.MsgAPDUProx {
			apdus++
		}
		return 0, nil, false
	})
	p := make([]byte, 21)
	copy(p[14:18], []byte{0x12, 0x34, 0x56, 0x78})
	p[18], p[20] = 0x04, 0x20 // ATQA, SAK with the ISO-DEP bit
	fp := Identify(r, ipp.Frame{Type: ipp.MsgUnhandledCard, Payload: p}, Options{})
	if fp.Family != FamilyISODEP || apdus != 0 {
		t.Errorf("family %s, %d APDUs sent", fp.Family, apdus)
	}
}

// identifyAPDU identifies a made-up card, answering its APDUs with answer.
func identifyAPDU(t *testing.T, answer func(n int, apdu []byte) []byte) (Fingerprint, int) {
	n := 0
	r, _ := newFake(t, func(req ipp.Frame) (byte, []byte, bool) {
		if req.Type != ipp.MsgAPDUProx {
			return 0, nil, false
		}
		n++
		return ipp.MsgAPDUProxReply, answer(n, req.Payload[1:]), true
	})
	fp := Identify(r, ipp.Frame{Type: ipp.MsgISORead, Payload: make([]byte, 12)}, Options{Settle: time.Millisecond})
	return fp, n
}

// One failed RF exchange, at any point, must not change what is read.
func TestIdentifyRetriesAnyCommand(t *testing.T) {
	calypso := func(apdu []byte) []byte {
		switch {
		case apdu[1] == 0xA4 && bytes.Contains(apdu, []byte("1TIC.ICA")):
			return []byte{0, 0, 0, 0x90, 0x00, 0x6F, 0x00}
		case apdu[1] == 0xB2:
			return []byte{0, 0, 0, 0x90, 0x00, 0x12, 0x34}
		}
		return []byte{0, 0, 0, 0x6A, 0x82}
	}
	want, n := identifyAPDU(t, func(_ int, a []byte) []byte { return calypso(a) })
	if want.CalypsoEnv != "1234" {
		t.Fatalf("env %q, notes %v", want.CalypsoEnv, want.Notes)
	}
	for fail := 1; fail <= n; fail++ {
		got, _ := identifyAPDU(t, func(i int, a []byte) []byte {
			if i == fail {
				return []byte{0, 0, 0x65, 0, 0}
			}
			return calypso(a)
		})
		if got.CalypsoEnv != want.CalypsoEnv || !slices.Equal(got.SelectAIDs, want.SelectAIDs) {
			t.Errorf("APDU %d failed once: env %q, select %v", fail, got.CalypsoEnv, got.SelectAIDs)
		}
	}
}

// A card that refuses everything must not be retried on every command.
func TestIdentifyRefusingCardIsQuick(t *testing.T) {
	distinct := map[string]bool{}
	_, n := identifyAPDU(t, func(_ int, a []byte) []byte {
		distinct[string(a)] = true
		return []byte{0, 0, 0x65, 0, 0}
	})
	if n != len(distinct)+2 {
		t.Errorf("%d APDUs for %d commands, want 2 retries in all", n, len(distinct))
	}
}

func TestIdentifyManyDESFireAIDs(t *testing.T) {
	fp, _ := identifyAPDU(t, func(_ int, a []byte) []byte {
		switch a[1] {
		case 0x6A:
			return append([]byte{0, 0, 0, 0x91, 0xAF}, bytes.Repeat([]byte{1, 2, 3}, 19)...)
		case 0xAF:
			return []byte{0, 0, 0, 0x91, 0x00, 0x0A, 0x0B, 0x0C}
		}
		return []byte{0, 0, 0, 0x6A, 0x82}
	})
	if len(fp.DESFireAIDs) != 20 || fp.DESFireAIDs[19] != "0C0B0A" {
		t.Errorf("%d AIDs: %v", len(fp.DESFireAIDs), fp.DESFireAIDs)
	}
}
