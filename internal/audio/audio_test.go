package audio

import (
	"bytes"
	"encoding/binary"
	"os"
	"testing"
)

func wav(rate, ch, bits int, extra []byte, data []byte) []byte {
	var b bytes.Buffer
	le := func(v any) { binary.Write(&b, binary.LittleEndian, v) }
	b.WriteString("RIFF")
	le(uint32(0)) // size not checked
	b.WriteString("WAVE")
	b.WriteString("fmt ")
	le(uint32(16))
	le(uint16(1))
	le(uint16(ch))
	le(uint32(rate))
	le(uint32(rate * ch * bits / 8))
	le(uint16(ch * bits / 8))
	le(uint16(bits))
	b.Write(extra) // e.g. a LIST chunk before data, as ffmpeg writes
	b.WriteString("data")
	le(uint32(len(data)))
	b.Write(data)
	return b.Bytes()
}

func TestParseWAV(t *testing.T) {
	list := append([]byte("LIST\x05\x00\x00\x00abcde"), 0) // odd size: padded
	w, err := parseWAV(bytes.NewReader(wav(44100, 1, 16, list, []byte{1, 2, 3, 4})))
	if err != nil {
		t.Fatal(err)
	}
	if w.rate != 44100 || w.channels != 1 || w.bits != 16 || !bytes.Equal(w.data, []byte{1, 2, 3, 4}) {
		t.Errorf("%+v", w)
	}
	if _, err := parseWAV(bytes.NewReader([]byte("nope"))); err == nil {
		t.Error("expected error for non-WAV")
	}
}

func TestRateCorrection(t *testing.T) {
	defer func(s float64) { rateScale = s }(rateScale)
	rateScale = nominalRate / 49434.0
	path := t.TempDir() + "/c.wav"
	if err := writeFile(path, wav(44100, 1, 16, nil, make([]byte, 8))); err != nil {
		t.Fatal(err)
	}
	cmd, err := aplayCmd(path)
	if err != nil {
		t.Fatal(err)
	}
	// 44100 * 48000 / 49434 = 42821
	want := []string{"aplay", "-q", "-t", "raw", "-f", "S16_LE", "-c", "1", "-r", "42821"}
	if len(cmd.Args) != len(want) {
		t.Fatalf("args %v", cmd.Args)
	}
	for i := range want {
		if cmd.Args[i] != want[i] {
			t.Fatalf("args %v want %v", cmd.Args, want)
		}
	}
}

func writeFile(p string, b []byte) error { return os.WriteFile(p, b, 0o644) }

// A chunk size of 2^31 or more (streaming encoders write 0xFFFFFFFF) used
// to turn negative on the 32-bit PM3 and panic; it is clamped to the file.
func TestParseWAVHugeChunkSize(t *testing.T) {
	b := wav(44100, 1, 16, nil, []byte{1, 2, 3, 4})
	binary.LittleEndian.PutUint32(b[len(b)-8:], 0xFFFFFFFF)
	w, err := parseWAV(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(w.data, []byte{1, 2, 3, 4}) {
		t.Errorf("data = %x", w.data)
	}
}
