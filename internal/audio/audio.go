// Package audio powers up the PM3 speaker amplifier and plays WAV files via
// ALSA's aplay.
package audio

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"time"
)

// nominalRate is the rate the ALSA dmix device (and so the hardware) is
// asked to run at; see /etc/asound.conf.
const nominalRate = 48000

// rateScale corrects for the PM3's audio clock: the SSI port's dividers
// cannot make 48 kHz exactly, so the hardware really runs faster and every
// sound plays sharp. Files are declared to ALSA at rate*rateScale so they
// come out at the right speed and pitch. 1 means no correction.
var rateScale = 1.0

// clockFix makes the codec follow the SSI bit clock (see codec_linux.go);
// on with a measured rate, since the two go together.
var clockFix bool

// fixClock applies the codec clock fix if enabled.
func fixClock() {
	if !clockFix {
		return
	}
	if err := followBCLK(); err != nil {
		log.Printf("audio: codec clock: %v", err)
	}
}

// Player plays one sound at a time; starting a new one stops the previous.
type Player struct {
	mu  sync.Mutex
	cur *exec.Cmd
}

// Init switches on the external amplifier, sets mixer levels and powers
// the codec up for good. volume is an amixer value: a step such as "103"
// (0-175, 0.5 dB each) or a percentage such as "59%". actualRate is the
// hardware's measured output rate when asked for 48 kHz (0 = assume exact).
func Init(volume string, actualRate int) {
	if actualRate > 0 {
		rateScale = nominalRate / float64(actualRate)
		clockFix = true
	}
	run("NxExe", "pic32", "valuewrite", "0x07e0", "1")
	run("alsactl", "-f", "/etc/asound.state", "restore")
	run("amixer", "-q", "-c", "0", "sset", "LO Driver Gain", "6")
	run("amixer", "-q", "-c", "0", "sset", "PCM", volume)
	keepPowered()
}

func run(name string, args ...string) {
	if out, err := exec.Command(name, args...).CombinedOutput(); err != nil {
		log.Printf("audio init: %s %v: %v %s", name, args, err, out)
	}
}

// keepPowered stops the codec powering its outputs down between sounds.
// By default ASoC powers down 5 s after a stream closes, and powering back
// up makes the speaker pop at the start of the next sound.
func keepPowered() {
	paths, _ := filepath.Glob("/sys/devices/*/sound/*/pmdown_time")
	for _, p := range paths {
		if err := os.WriteFile(p, []byte("2147483647"), 0o644); err != nil {
			log.Printf("audio init: %s: %v", p, err)
		}
	}
	holdStream()
}

// holdStream keeps a silent stream playing through the dmix device for as
// long as this process runs. Every sound then mixes into an already-open
// hardware stream: the codec stays powered (no pop) and the driver does
// not reprogram the codec clocks for each sound, which would undo
// fixClock. It returns once the stream is open and the clock fixed; if the
// stream ever stops it is restarted.
func holdStream() {
	ready := make(chan struct{})
	go func() {
		first := true
		for {
			cmd := exec.Command("aplay", "-q", "-t", "raw", "-f", "S16_LE",
				"-r", fmt.Sprint(nominalRate), "-c", "2", "/dev/zero")
			cmd.SysProcAttr = holderAttr()
			err := cmd.Start()
			if err == nil {
				time.Sleep(300 * time.Millisecond) // stream open, hw configured
			}
			fixClock()
			if first {
				close(ready)
				first = false
			}
			if err != nil {
				log.Printf("audio: silence stream: %v", err)
				return
			}
			err = cmd.Wait()
			log.Printf("audio: silence stream ended (%v); restarting", err)
			time.Sleep(time.Second)
		}
	}()
	<-ready
}

// Play starts playing a WAV file without waiting for it to finish.
func (p *Player) Play(path string) {
	if path == "" {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.cur != nil && p.cur.Process != nil {
		p.cur.Process.Kill()
	}
	fixClock()
	cmd, err := aplayCmd(path)
	if err == nil {
		err = cmd.Start()
	}
	if err != nil {
		log.Printf("aplay %s: %v", path, err)
		p.cur = nil
		return
	}
	p.cur = cmd
	go cmd.Wait()
}

// PlayWait plays a file and blocks until it finishes.
func PlayWait(path string) error {
	fixClock()
	cmd, err := aplayCmd(path)
	if err != nil {
		return err
	}
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	return cmd.Run()
}

// aplayCmd returns an aplay command that plays a PCM WAV file at its rate
// corrected by rateScale: the samples are streamed raw, with the rate
// given on the command line instead of from the header.
func aplayCmd(path string) (*exec.Cmd, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	w, err := parseWAV(f)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	var format string
	switch w.bits {
	case 16:
		format = "S16_LE"
	case 24:
		format = "S24_3LE"
	case 32:
		format = "S32_LE"
	case 8:
		format = "U8"
	default:
		return nil, fmt.Errorf("%s: unsupported %d-bit samples", path, w.bits)
	}
	rate := int(float64(w.rate)*rateScale + 0.5)
	cmd := exec.Command("aplay", "-q", "-t", "raw", "-f", format,
		"-c", fmt.Sprint(w.channels), "-r", fmt.Sprint(rate))
	cmd.Stdin = bytes.NewReader(w.data)
	return cmd, nil
}

type wavInfo struct {
	rate, channels, bits int
	data                 []byte
}

// parseWAV reads a RIFF/WAVE file with PCM samples.
func parseWAV(r io.Reader) (wavInfo, error) {
	var w wavInfo
	b, err := io.ReadAll(r)
	if err != nil {
		return w, err
	}
	if len(b) < 12 || string(b[0:4]) != "RIFF" || string(b[8:12]) != "WAVE" {
		return w, errors.New("not a WAV file")
	}
	for p := 12; p+8 <= len(b); {
		id := string(b[p : p+4])
		// The size is a uint32: kept wide so that on the 32-bit PM3 a huge
		// one (streaming encoders write 0xFFFFFFFF) can't turn negative,
		// and clamped to what the file holds.
		n := int(min(uint64(binary.LittleEndian.Uint32(b[p+4:p+8])), uint64(len(b)-p-8)))
		body := b[p+8 : p+8+n]
		switch id {
		case "fmt ":
			if len(body) < 16 {
				return w, errors.New("short fmt chunk")
			}
			tag := binary.LittleEndian.Uint16(body[0:2])
			if tag != 1 && tag != 0xFFFE { // PCM, WAVE_FORMAT_EXTENSIBLE
				return w, fmt.Errorf("unsupported WAV encoding %#x", tag)
			}
			w.channels = int(binary.LittleEndian.Uint16(body[2:4]))
			w.rate = int(binary.LittleEndian.Uint32(body[4:8]))
			w.bits = int(binary.LittleEndian.Uint16(body[14:16]))
		case "data":
			w.data = body
		}
		p += 8 + n + n%2
	}
	if w.rate == 0 || w.data == nil {
		return w, errors.New("missing fmt or data chunk")
	}
	return w, nil
}
