package audio

import (
	"os"
	"syscall"

	"golang.org/x/sys/unix"
)

const (
	codecBus  = "/dev/i2c-0"
	codecAddr = 0x18
)

func i2cSlaveForce(f *os.File) error {
	const I2C_SLAVE_FORCE = 0x0706
	return unix.IoctlSetInt(int(f.Fd()), I2C_SLAVE_FORCE, codecAddr)
}

func codecOpen() (*os.File, error) {
	f, err := os.OpenFile(codecBus, os.O_RDWR, 0)
	if err != nil {
		return nil, err
	}
	if err := i2cSlaveForce(f); err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

// i2cCodec is the codec's registers over I2C.
type i2cCodec struct{ f *os.File }

func (c i2cCodec) write(reg, val byte) error {
	_, err := c.f.Write([]byte{reg, val})
	return err
}

func (c i2cCodec) read(reg byte) (byte, error) {
	if _, err := c.f.Write([]byte{reg}); err != nil {
		return 0, err
	}
	b := make([]byte, 1)
	_, err := c.f.Read(b)
	return b[0], err
}

// followBCLK re-clocks the codec from the bit clock unless it already is.
func followBCLK() error {
	f, err := codecOpen()
	if err != nil {
		return err
	}
	defer f.Close()
	return clockFromBCLK(i2cCodec{f})
}

// holderAttr makes the silence stream die with this process.
func holderAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL}
}
