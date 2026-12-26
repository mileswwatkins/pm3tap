package main

import (
	"testing"
	"time"
)

func TestFormatUptime(t *testing.T) {
	for _, c := range []struct {
		d    time.Duration
		want string
	}{
		{0, "00:00"},
		{59 * time.Second, "00:00"},
		{2*time.Hour + 17*time.Minute, "02:17"},
		{4*24*time.Hour + 2*time.Hour + 17*time.Minute + 30*time.Second, "4D 02:17"},
	} {
		if got := formatUptime(c.d); got != c.want {
			t.Errorf("formatUptime(%v) = %q, want %q", c.d, got, c.want)
		}
	}
}
