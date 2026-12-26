package rules

import (
	"math/rand/v2"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/mileswwatkins/pm3tap/internal/card"
)

func testConfig(cards ...*Card) *Config {
	c := &Config{Cards: cards}
	seen := map[string]bool{}
	for _, k := range cards {
		if !seen[k.Agency] {
			c.Agencies = append(c.Agencies, &Agency{ID: k.Agency})
			seen[k.Agency] = true
		}
	}
	return c
}

func defaultCards() *Config {
	return testConfig(
		&Card{ID: "aid_card", Agency: "agency_a", Match: Match{SelectAIDs: []string{"F0010203040506"}}},
		&Card{ID: "uid_card", Agency: "agency_b", Match: Match{UIDs: []string{"0a0b0c0d"}}},
		&Card{ID: "clipper", Agency: "bay_area", Match: Match{DESFireAIDs: []string{"9011F2"}}},
		&Card{ID: "classic_card", Agency: "agency_c", Match: Match{Families: []string{"mifare_classic"}}},
		&Card{ID: "uid_card_2", Agency: "agency_c", Match: Match{UIDs: []string{"C0FFEE01"}}},
	)
}

func identifyIDs(c *Config, fp card.Fingerprint) (string, string) {
	k, a, _ := c.Identify(fp)
	if k == nil {
		return "", ""
	}
	return k.ID, a.ID
}

func TestIdentifyPriority(t *testing.T) {
	c := defaultCards()
	cases := []struct {
		fp           card.Fingerprint
		card, agency string
	}{
		// Enrolled UID beats a generic AID match (two card types can share an AID).
		{card.Fingerprint{UID: "0A0B0C0D", SelectAIDs: []string{"F0010203040506"}}, "uid_card", "agency_b"},
		{card.Fingerprint{UID: "11111111", SelectAIDs: []string{"f0010203040506"}}, "aid_card", "agency_a"},
		{card.Fingerprint{UID: "22", DESFireAIDs: []string{"FFFFFF", "9011F2"}}, "clipper", "bay_area"},
		{card.Fingerprint{Family: "mifare_classic"}, "classic_card", "agency_c"},
		// Two cards, one agency.
		{card.Fingerprint{UID: "c0ffee01", Family: "mifare_classic"}, "uid_card_2", "agency_c"},
		{card.Fingerprint{UID: "33", Family: "desfire"}, "", ""},
	}
	for _, tc := range cases {
		k, a := identifyIDs(c, tc.fp)
		if k != tc.card || a != tc.agency {
			t.Errorf("%+v: got %q/%q want %q/%q", tc.fp, k, a, tc.card, tc.agency)
		}
	}
}

func TestResolve(t *testing.T) {
	c := defaultCards()
	for id, want := range map[string]string{"agency_c": "agency_c", "classic_card": "agency_c", "uid_card_2": "agency_c", "nope": ""} {
		got := ""
		if a := c.Resolve(id); a != nil {
			got = a.ID
		}
		if got != want {
			t.Errorf("Resolve(%q) = %q, want %q", id, got, want)
		}
	}
}

func writeConfig(t *testing.T, agencies, cards string) (string, string) {
	dir := t.TempDir()
	ap, cp := filepath.Join(dir, "agencies.json"), filepath.Join(dir, "cards.json")
	os.WriteFile(ap, []byte(agencies), 0644)
	os.WriteFile(cp, []byte(cards), 0644)
	return ap, cp
}

func TestEnrollMovesUIDAndSavesCardsOnly(t *testing.T) {
	agencies := `{"volume":"50%","agencies":[{"id":"agency_a"},{"id":"agency_b"}]}`
	ap, cp := writeConfig(t, agencies,
		`{"cards":[{"id":"aid_card","agency":"agency_a","match":{}},{"id":"uid_card","agency":"agency_b","match":{"uids":["0a0b0c0d"]}}]}`)
	c, err := Load(ap, cp)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Enroll("aid_card", card.Fingerprint{UID: "0A0B0C0D"}); err != nil {
		t.Fatal(err)
	}
	if len(c.Card("uid_card").Match.UIDs) != 0 {
		t.Error("UID not removed from previous card")
	}
	if err := c.Save(); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(ap); string(b) != agencies {
		t.Errorf("agencies.json was rewritten: %s", b)
	}
	c2, err := Load(ap, cp)
	if err != nil {
		t.Fatal(err)
	}
	if k, a := identifyIDs(c2, card.Fingerprint{UID: "0a0b0c0d"}); k != "aid_card" || a != "agency_a" {
		t.Errorf("after reload got %q/%q", k, a)
	}
	if got, want := c2.ScreenPath(c2.Agency("agency_a")), filepath.Join(filepath.Dir(ap), "assets", "agency_a", "accepted.png"); got != want {
		t.Errorf("screen path %q, want %q", got, want)
	}
	if c2.ChimePath(c2.Agency("agency_a")) != "" {
		t.Error("missing chime should give an empty path")
	}
}

func TestLoadRejectsBadConfig(t *testing.T) {
	cases := map[string][2]string{
		"duplicate agency":  {`{"agencies":[{"id":"a"},{"id":"a"}]}`, `{"cards":[]}`},
		"duplicate card":    {`{"agencies":[{"id":"a"}]}`, `{"cards":[{"id":"x","agency":"a"},{"id":"x","agency":"a"}]}`},
		"unknown agency":    {`{"agencies":[{"id":"a"}]}`, `{"cards":[{"id":"x","agency":"b"}]}`},
		"silent with chime": {`{"agencies":[{"id":"a","silent":true}]}`, `{"cards":[]}`},
	}
	for name, files := range cases {
		ap, cp := writeConfig(t, files[0], files[1])
		if name == "silent with chime" {
			os.MkdirAll(filepath.Join(filepath.Dir(ap), "assets", "a"), 0755)
			os.WriteFile(filepath.Join(filepath.Dir(ap), "assets", "a", "chime.wav"), []byte("RIFF"), 0644)
		}
		if _, err := Load(ap, cp); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
}

// Type-B cards have no UID: they are told apart by CEPAS, the Calypso
// network, and finally the family. Values are made up, in the shape of real ones.
func TestIdentifyTypeB(t *testing.T) {
	c := testConfig(
		&Card{ID: "cepas_card", Agency: "agency_d", Match: Match{SelectAIDs: []string{card.MarkerCEPAS}}},
		&Card{ID: "calypso_a", Agency: "agency_e", Match: Match{CalypsoEnvs: []string{"1234"}}},
		&Card{ID: "calypso_b", Agency: "agency_f", Match: Match{CalypsoEnvs: []string{"5678"}}},
		&Card{ID: "typeb_card", Agency: "agency_g", Match: Match{Families: []string{"iso:04"}}},
	)
	cases := []struct {
		fp   card.Fingerprint
		want string
	}{
		{card.Fingerprint{Family: "iso:04", UID: "1000000000000001", SelectAIDs: []string{"CEPAS"}}, "cepas_card"},
		{card.Fingerprint{Family: "iso:04", CalypsoEnv: "12340000000000000000000000"}, "calypso_a"},
		{card.Fingerprint{Family: "iso:04", CalypsoEnv: "567800000000000000000000"}, "calypso_b"},
		{card.Fingerprint{Family: "iso:04"}, "typeb_card"},
		{card.Fingerprint{Family: "iso:04", CalypsoEnv: "99990000"}, "typeb_card"},
	}
	for _, tc := range cases {
		if got, _ := identifyIDs(c, tc.fp); got != tc.want {
			t.Errorf("%+v: got %q want %q", tc.fp, got, tc.want)
		}
	}
}

func TestNextIdleNeverRepeats(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	for _, n := range []int{2, 3, 5} {
		var set []*Agency
		for i := range n {
			set = append(set, &Agency{ID: string(rune('a' + i))})
		}
		seen := map[*Agency]bool{}
		cur := NextIdle(set, nil, r)
		for range 10000 {
			next := NextIdle(set, cur, r)
			if next == cur {
				t.Fatalf("n=%d: %s twice in a row", n, cur.ID)
			}
			seen[next] = true
			cur = next
		}
		if len(seen) != n {
			t.Errorf("n=%d: only %d agencies shown", n, len(seen))
		}
	}
	one := []*Agency{{ID: "a"}}
	if NextIdle(one, one[0], r) != one[0] {
		t.Error("single agency not kept")
	}
	if NextIdle(nil, nil, r) != nil {
		t.Error("empty set should give nil")
	}
}

func TestIdleAfterTap(t *testing.T) {
	r := rand.New(rand.NewPCG(3, 4))
	a, b, c := &Agency{ID: "a"}, &Agency{ID: "b"}, &Agency{ID: "c"}
	set := []*Agency{a, b, c}
	noIdle := &Agency{ID: "x"}

	// A tapped agency with an idle screen gets it, even if already showing.
	for _, cur := range []*Agency{nil, a, b} {
		if got := IdleAfterTap(set, cur, b, r); got != b {
			t.Errorf("cur=%v, tapped b: got %s, want b", cur, got.ID)
		}
	}
	// Without one, a random other idle screen, never the current one.
	for range 1000 {
		if got := IdleAfterTap(set, a, noIdle, r); got == a || got == nil {
			t.Fatalf("tapped agency without idle: got %v", got)
		}
	}
	if IdleAfterTap(nil, nil, noIdle, r) != nil {
		t.Error("empty set should give nil")
	}
}

func TestIdleAgenciesAndPeriod(t *testing.T) {
	ap, cp := writeConfig(t, `{"agencies":[{"id":"a"},{"id":"b"},{"id":"c"}]}`, `{"cards":[]}`)
	for _, id := range []string{"a", "c"} {
		d := filepath.Join(filepath.Dir(ap), "assets", id)
		os.MkdirAll(d, 0755)
		os.WriteFile(filepath.Join(d, "idle.png"), []byte("png"), 0644)
	}
	c, err := Load(ap, cp)
	if err != nil {
		t.Fatal(err)
	}
	set := c.IdleAgencies()
	if len(set) != 2 || set[0].ID != "a" || set[1].ID != "c" {
		t.Errorf("idle agencies %v", set)
	}
	if c.IdlePeriod() != 3*time.Hour {
		t.Errorf("default period %v", c.IdlePeriod())
	}

	ap, cp = writeConfig(t, `{"idle_rotate":"90m","agencies":[]}`, `{"cards":[]}`)
	if c2, err := Load(ap, cp); err != nil || c2.IdlePeriod() != 90*time.Minute {
		t.Errorf("custom period not honoured (err %v)", err)
	}
	for _, bad := range []string{"often", "0s", "-1h"} {
		ap, cp = writeConfig(t, `{"idle_rotate":"`+bad+`","agencies":[]}`, `{"cards":[]}`)
		if _, err := Load(ap, cp); err == nil {
			t.Errorf("idle_rotate %q accepted", bad)
		}
	}
}
