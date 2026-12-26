package audio

import (
	"errors"
	"testing"
)

// fakeCodec holds registers and can fail one write.
type fakeCodec struct {
	regs   map[byte]byte
	writes int
	failAt int // fail this write (counted from 1), once
}

func (c *fakeCodec) read(reg byte) (byte, error) { return c.regs[reg], nil }
func (c *fakeCodec) write(reg, val byte) error {
	c.writes++
	if c.writes == c.failAt {
		return errors.New("i2c")
	}
	c.regs[reg] = val
	return nil
}

func (c *fakeCodec) clocked() bool {
	return c.regs[regClkMux] == clkMuxBCLK && c.regs[regPLLPR] == pllPRBCLK &&
		c.regs[regPLLJ] == pllJBCLK && c.regs[regNDAC] == 0x88
}

// driverRegs are the codec's dividers as the driver sets them for 48 kHz.
func driverRegs() map[byte]byte {
	return map[byte]byte{regClkMux: 0x03, regPLLPR: 0x91, regPLLJ: 7, regNDAC: 0x88, regMDAC: 0x82, regDOSRLSB: 0x80}
}

func TestClockFromBCLK(t *testing.T) {
	c := &fakeCodec{regs: driverRegs()}
	if err := clockFromBCLK(c); err != nil || !c.clocked() {
		t.Fatalf("err %v, regs %x", err, c.regs)
	}
	// Already done: only the page is selected, so the sound isn't disturbed.
	c.writes = 0
	if err := clockFromBCLK(c); err != nil || c.writes != 1 {
		t.Errorf("err %v, %d writes on the second call, want 1", err, c.writes)
	}
}

// Whichever write fails, the next call has to finish the job.
func TestClockFromBCLKRecovers(t *testing.T) {
	for failAt := 1; ; failAt++ {
		c := &fakeCodec{regs: driverRegs(), failAt: failAt}
		if err := clockFromBCLK(c); err == nil {
			if failAt < 9 {
				t.Fatalf("only %d writes", failAt-1)
			}
			return
		}
		if err := clockFromBCLK(c); err != nil || !c.clocked() {
			t.Errorf("write %d failed: err %v, regs %x after the next call", failAt, err, c.regs)
		}
	}
}
