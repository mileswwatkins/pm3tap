//go:build !linux

package audio

import "syscall"

func holderAttr() *syscall.SysProcAttr { return nil }

func followBCLK() error { return nil }
