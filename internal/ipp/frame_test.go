package ipp

import (
	"bytes"
	"encoding/hex"
	"strings"
	"testing"
)

func mustHex(s string) []byte {
	b, err := hex.DecodeString(strings.ReplaceAll(s, " ", ""))
	if err != nil {
		panic(err)
	}
	return b
}

// Example frames captured on real hardware, from https://wiki.pm3.dev/cvend.
var wikiFrames = []struct {
	name string
	raw  string
	want Frame
}{
	{"GetVersion", "BC 22 00 BC 00 01 58 60 2A 71 4F 60",
		Frame{Seq: 0x22, Type: MsgDESFireCmd, Payload: mustHex("60")}},
	{"SelectApp", "BC 23 00 BC 00 04 AA 5A 2B C3 F9 11 A8 A5 6A",
		Frame{Seq: 0x23, Type: MsgDESFireCmd, Payload: mustHex("5A2BC3F9")}},
	{"DESFireRead", "BC B6 00 B9 00 0B BB 0C 00 00 00 04 8A 6E F2 9B 14 90 79 CB 8C F0",
		Frame{Seq: 0xB6, Type: MsgDESFireRead, Payload: mustHex("0C000000048A6EF29B1490")}},
	{"GetVersionReply", "BC B7 22 BD 00 1E 3D 00 00 04 01 01 33 00 16 05 04 01 01 03 00 16 05 04 8A 6E F2 9B 14 90 20 48 73 30 30 50 22 C9 8C 7E 9B",
		Frame{Seq: 0xB7, ReplyTo: 0x22, Type: MsgDESFireCmdReply, Payload: mustHex("0000040101330016050401010300160504 8A6EF29B149020487330305022")}},
	{"SelectReply", "BC B8 23 BD 00 02 E3 01 FD E0 52 31 64",
		Frame{Seq: 0xB8, ReplyTo: 0x23, Type: MsgDESFireCmdReply, Payload: mustHex("01FD")}},
}

func TestEncodeMatchesWiki(t *testing.T) {
	for _, tc := range wikiFrames {
		got := Encode(tc.want)
		if !bytes.Equal(got, mustHex(tc.raw)) {
			t.Errorf("%s: encode = % X, want %s", tc.name, got, tc.raw)
		}
	}
}

func TestDecodeStreamWithGarbage(t *testing.T) {
	var d Decoder
	d.Write([]byte{0x00, 0xBC, 0x13}) // garbage incl. false sync
	for _, tc := range wikiFrames {
		raw := mustHex(tc.raw)
		// Feed in two halves to exercise partial reads.
		d.Write(raw[:5])
		if tc.name != "GetVersion" { // first call may consume garbage only
			if _, ok := d.Next(); ok {
				t.Fatalf("%s: frame decoded from partial data", tc.name)
			}
		}
		d.Write(raw[5:])
		f, ok := d.Next()
		if !ok {
			t.Fatalf("%s: no frame decoded", tc.name)
		}
		if f.Seq != tc.want.Seq || f.ReplyTo != tc.want.ReplyTo || f.Type != tc.want.Type || !bytes.Equal(f.Payload, tc.want.Payload) {
			t.Errorf("%s: got %v want %v", tc.name, f, tc.want)
		}
	}
	if d.Dropped != 3 {
		t.Errorf("dropped = %d, want 3", d.Dropped)
	}
}

func TestCorruptTrailerRejected(t *testing.T) {
	raw := mustHex(wikiFrames[4].raw)
	raw[len(raw)-1] ^= 0xFF
	var d Decoder
	d.Write(raw)
	if _, ok := d.Next(); ok {
		t.Fatal("corrupt frame accepted")
	}
}

func TestCheckValues(t *testing.T) {
	if got := CRC8Maxim([]byte("123456789")); got != 0xA1 {
		t.Errorf("CRC8Maxim = %02X", got)
	}
	if got := CRC32Jam([]byte("123456789")); got != 0x340BC6D9 {
		t.Errorf("CRC32Jam = %08X", got)
	}
}

// A stray sync byte whose CRC-8 happens to match must not make the decoder
// wait for the huge payload its length field claims.
func TestImpossibleLengthRejected(t *testing.T) {
	hdr := []byte{Sync, 0x01, 0x00, MsgLog, 0xF0, 0x00}
	hdr = append(hdr, CRC8Maxim(hdr))
	var d Decoder
	d.Write(hdr)
	d.Write(mustHex(wikiFrames[0].raw))
	f, ok := d.Next()
	if !ok || f.Seq != wikiFrames[0].want.Seq {
		t.Fatalf("got %v, %v; want the frame after the false header", f, ok)
	}
}
