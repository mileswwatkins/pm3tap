package main

import (
	"testing"
	"time"

	"github.com/mileswwatkins/pm3tap/internal/card"
)

func TestSameCard(t *testing.T) {
	fp := func(family, uid string) card.Fingerprint { return card.Fingerprint{Family: family, UID: uid} }
	soon, later := 100*time.Millisecond, time.Second
	for _, c := range []struct {
		name    string
		q, last card.Fingerprint
		since   time.Duration
		want    bool
	}{
		{"same UID", fp("iso:01", "12345678"), fp("iso:01", "12345678"), later, true},
		{"other UID", fp("iso:01", "12345678"), fp("iso:01", "87654321"), soon, false},
		{"other family", fp("iso:01", ""), fp("iso:04", ""), soon, false},
		{"type B, still on", fp("iso:04", ""), fp("iso:04", ""), soon, true},
		{"type B, tapped again", fp("iso:04", ""), fp("iso:04", ""), later, false},
		{"made-up UID, still on", fp("iso:01", "08111111"), fp("iso:01", "08222222"), soon, true},
		{"made-up UID, tapped again", fp("iso:01", "08111111"), fp("iso:01", "08222222"), later, false},
		{"made-up UID, then a card", fp("iso:01", "12345678"), fp("iso:01", "08222222"), soon, false},
	} {
		if got := sameCard(c.q, c.last, c.since); got != c.want {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
}
