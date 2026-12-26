//go:build !linux

package ipp

import (
	"errors"
	"os"
)

// OpenSerial is only supported on the device (Linux).
func OpenSerial(path string) (*os.File, error) {
	return nil, errors.New("serial port access is only implemented on linux")
}
