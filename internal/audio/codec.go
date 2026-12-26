package audio

import (
	"fmt"
	"time"
)

// The PM3's TLV320AIC3204 codec (I2C bus 0, address 0x18) is a clock slave
// of the i.MX SSI port, which sends 49.4k frames/s when asked for 48 kHz.
// The driver clocks the codec's DAC from its own PLL fed by the 24 MHz
// MCLK, at exactly 48 kHz, so the DAC drops ~1,400 samples a second: pure
// tones come out rough. clockFromBCLK feeds the PLL from the bit clock instead
// (BCLK = 32 x fs; PLL = BCLK x R x J / P = 64 x BCLK = 2048 x fs, and
// NDAC x MDAC x DOSR = 2048), so the DAC runs in step with the frames.
const (
	regPage    = 0x00
	regClkMux  = 0x04 // [3:2] PLL_CLKIN, [1:0] CODEC_CLKIN
	regPLLPR   = 0x05 // [7] power, [6:4] P, [3:0] R
	regPLLJ    = 0x06
	regPLLDMSB = 0x07
	regPLLDLSB = 0x08
	regNDAC    = 0x0B // [7] power, [6:0] divider
	regMDAC    = 0x0C
	regDOSRMSB = 0x0D
	regDOSRLSB = 0x0E

	clkMuxBCLK = 0x07 // PLL_CLKIN = BCLK, CODEC_CLKIN = PLL
	pllPRBCLK  = 0x92 // power on, P = 1, R = 2
	pllJBCLK   = 32
)

// codecRegs reads and writes the codec's registers.
type codecRegs interface {
	read(reg byte) (byte, error)
	write(reg, val byte) error
}

// clockFromBCLK re-clocks the codec from the bit clock unless it already is.
func clockFromBCLK(c codecRegs) error {
	if err := c.write(regPage, 0); err != nil {
		return err
	}
	// Every register is checked, not just the clock mux: a write that failed
	// part way leaves the mux switched but the clock stopped, which is
	// silent until it is redone.
	pll := [][2]byte{
		{regClkMux, clkMuxBCLK},
		{regPLLJ, pllJBCLK},
		{regPLLDMSB, 0},
		{regPLLDLSB, 0},
		{regPLLPR, pllPRBCLK}, // last: powers the PLL on
	}
	done := true
	for _, s := range pll {
		v, err := c.read(s[0])
		if err != nil {
			return err
		}
		done = done && v == s[1]
	}
	var d [4]byte
	for i, r := range []byte{regNDAC, regMDAC, regDOSRMSB, regDOSRLSB} {
		var err error
		if d[i], err = c.read(r); err != nil {
			return err
		}
	}
	if done && d[0]&0x80 != 0 {
		return nil
	}
	// Only valid for the driver's 48 kHz dividers.
	ndac, mdac := int(d[0]&0x7F), int(d[1]&0x7F)
	dosr := int(d[2]&0x03)<<8 | int(d[3])
	if ndac == 0 {
		ndac = 128
	}
	if mdac == 0 {
		mdac = 128
	}
	if dosr == 0 {
		dosr = 1024
	}
	if ndac*mdac*dosr != 2048 {
		return fmt.Errorf("unexpected codec dividers NDAC=%d MDAC=%d DOSR=%d", ndac, mdac, dosr)
	}
	// Stop NDAC and the PLL, switch the PLL input, restart.
	steps := append([][2]byte{
		{regNDAC, d[0] &^ 0x80},
		{regPLLPR, pllPRBCLK &^ 0x80},
	}, pll...)
	for _, s := range steps {
		if err := c.write(s[0], s[1]); err != nil {
			return err
		}
	}
	time.Sleep(20 * time.Millisecond) // PLL lock
	return c.write(regNDAC, d[0]|0x80)
}
