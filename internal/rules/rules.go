// Package rules maps card fingerprints to cards (cards.json) and cards to the
// agency or area whose validator they are shown with (agencies.json).
package rules

import (
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/mileswwatkins/pm3tap/internal/card"
)

// Match lists the ways a card can be recognised.
type Match struct {
	// UIDs of specific enrolled cards (hex, case-insensitive).
	UIDs []string `json:"uids,omitempty"`
	// DESFireAIDs: any card holding one of these applications matches.
	DESFireAIDs []string `json:"desfire_aids,omitempty"`
	// SelectAIDs: any ISO-DEP card that answers SELECT for one of these.
	SelectAIDs []string `json:"select_aids,omitempty"`
	// CalypsoEnvs: hex prefixes of the Calypso environment record (it starts
	// with the network's country and operator codes).
	CalypsoEnvs []string `json:"calypso_envs,omitempty"`
	// Families: chip family as reported in Fingerprint.Family (last resort).
	Families []string `json:"families,omitempty"`
}

// Agency is a transit operator, or an area whose operators share one card.
// Its accepted screen and chime are assets/<id>/accepted.png and
// assets/<id>/chime.wav, relative to agencies.json; assets/<id>/idle.png, if
// present, puts its "awaiting tap" screen into the idle rotation.
type Agency struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	BgColor string `json:"bg_color,omitempty"`
	// Silent marks an agency whose real validators make no sound, as
	// opposed to one whose chime simply hasn't been added yet (which gets
	// the reader's buzzer instead).
	Silent bool `json:"silent,omitempty"`
}

// Card is a kind of fare card, and the agency it is shown as.
type Card struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Agency string `json:"agency"`
	Match  Match  `json:"match"`
}

// Settings is the contents of agencies.json.
type Settings struct {
	// IdleImage is shown while waiting for a tap when no agency has an
	// idle.png (optional).
	IdleImage string `json:"idle_image,omitempty"`
	// IdleRotate is how long each agency's idle screen is shown before
	// another is picked at random, as a Go duration ("3h", "90m").
	// Default 3h.
	IdleRotate string `json:"idle_rotate,omitempty"`
	// UnknownChime is played for unrecognised cards (optional; the reader's
	// buzzer is used otherwise).
	UnknownChime string `json:"unknown_chime,omitempty"`
	// Volume is the ALSA PCM level: a step such as "103" (0-175, 0.5 dB
	// each) or a percentage such as "59%".
	Volume string `json:"volume,omitempty"`
	// AudioRateHz is the speaker's measured real sample rate when the
	// hardware is asked for 48000 Hz; sounds are pitch-corrected for it.
	// 0 means no correction.
	AudioRateHz int       `json:"audio_rate_hz,omitempty"`
	Agencies    []*Agency `json:"agencies"`
}

type cardsFile struct {
	Cards []*Card `json:"cards"`
}

// Config is agencies.json and cards.json together.
type Config struct {
	Settings
	Cards []*Card

	dir       string // directory of agencies.json; assets are relative to it
	cardsPath string
}

// Load reads agencies.json and cards.json.
func Load(agenciesPath, cardsPath string) (*Config, error) {
	c := &Config{dir: filepath.Dir(agenciesPath), cardsPath: cardsPath}
	if err := readJSON(agenciesPath, &c.Settings); err != nil {
		return nil, err
	}
	var cf cardsFile
	if err := readJSON(cardsPath, &cf); err != nil {
		return nil, err
	}
	c.Cards = cf.Cards
	if c.IdleRotate != "" {
		if d, err := time.ParseDuration(c.IdleRotate); err != nil || d <= 0 {
			return nil, fmt.Errorf("%s: bad idle_rotate %q", agenciesPath, c.IdleRotate)
		}
	}
	agencies := map[string]bool{}
	for _, a := range c.Agencies {
		if a.ID == "" {
			return nil, fmt.Errorf("%s: agency with empty id", agenciesPath)
		}
		if agencies[a.ID] {
			return nil, fmt.Errorf("%s: duplicate agency id %q", agenciesPath, a.ID)
		}
		agencies[a.ID] = true
		if a.Silent && c.ChimePath(a) != "" {
			return nil, fmt.Errorf("%s: agency %q is marked silent but has a chime", agenciesPath, a.ID)
		}
	}
	cards := map[string]bool{}
	for _, k := range c.Cards {
		if k.ID == "" {
			return nil, fmt.Errorf("%s: card with empty id", cardsPath)
		}
		if cards[k.ID] {
			return nil, fmt.Errorf("%s: duplicate card id %q", cardsPath, k.ID)
		}
		cards[k.ID] = true
		if !agencies[k.Agency] {
			return nil, fmt.Errorf("%s: card %q: unknown agency %q", cardsPath, k.ID, k.Agency)
		}
	}
	return c, nil
}

func readJSON(path string, v any) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(b, v); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	return nil
}

// Save writes cards.json (the only file enrolment changes).
func (c *Config) Save() error {
	b, err := json.MarshalIndent(cardsFile{c.Cards}, "", "  ")
	if err != nil {
		return err
	}
	tmp := c.cardsPath + ".tmp"
	if err := writeSync(tmp, append(b, '\n')); err != nil {
		return err
	}
	if err := os.Rename(tmp, c.cardsPath); err != nil {
		return err
	}
	// Best effort: the rename itself, which a directory sync makes durable.
	if d, err := os.Open(filepath.Dir(c.cardsPath)); err == nil {
		d.Sync()
		d.Close()
	}
	return nil
}

// writeSync writes a file and waits until it is on the disk: the PM3 is
// switched off by cutting its power, and renaming a file whose data hasn't
// been written yet can leave an empty one behind.
func writeSync(path string, b []byte) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0644)
	if err != nil {
		return err
	}
	_, err = f.Write(b)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}

// Asset resolves a path relative to agencies.json.
func (c *Config) Asset(p string) string {
	if p == "" || filepath.IsAbs(p) {
		return p
	}
	return filepath.Join(c.dir, p)
}

// ScreenPath is the agency's accepted screen, which may not exist.
func (c *Config) ScreenPath(a *Agency) string {
	return c.Asset(filepath.Join("assets", a.ID, "accepted.png"))
}

// IdlePath is the agency's "awaiting tap" screen, or "" if it has none.
func (c *Config) IdlePath(a *Agency) string {
	p := c.Asset(filepath.Join("assets", a.ID, "idle.png"))
	if _, err := os.Stat(p); err != nil {
		return ""
	}
	return p
}

// IdleAgencies are the agencies that have an idle screen, in file order.
func (c *Config) IdleAgencies() []*Agency {
	var out []*Agency
	for _, a := range c.Agencies {
		if c.IdlePath(a) != "" {
			out = append(out, a)
		}
	}
	return out
}

// IdlePeriod is how long each idle screen stays up (default 3h).
func (c *Config) IdlePeriod() time.Duration {
	if d, err := time.ParseDuration(c.IdleRotate); err == nil && d > 0 {
		return d
	}
	return 3 * time.Hour
}

// NextIdle picks the next idle screen at random from set, never cur again
// straight away (unless it is the only one). It returns nil for an empty set.
func NextIdle(set []*Agency, cur *Agency, r *rand.Rand) *Agency {
	n := len(set)
	switch {
	case n == 0:
		return nil
	case n == 1:
		return set[0]
	}
	ci := slices.Index(set, cur)
	if ci < 0 {
		return set[r.IntN(n)]
	}
	i := r.IntN(n - 1)
	if i >= ci {
		i++
	}
	return set[i]
}

// IdleAfterTap picks the idle screen to show once a tapped card's accepted
// screen is done: the tapped agency's own idle screen if it has one (it is
// in set), otherwise another random one, as NextIdle.
func IdleAfterTap(set []*Agency, cur, tapped *Agency, r *rand.Rand) *Agency {
	if tapped != nil && slices.Contains(set, tapped) {
		return tapped
	}
	return NextIdle(set, cur, r)
}

// ChimePath is the agency's chime, or "" if it has none.
func (c *Config) ChimePath(a *Agency) string {
	p := c.Asset(filepath.Join("assets", a.ID, "chime.wav"))
	if _, err := os.Stat(p); err != nil {
		return ""
	}
	return p
}

// Agency returns the agency with the given id.
func (c *Config) Agency(id string) *Agency {
	for _, a := range c.Agencies {
		if a.ID == id {
			return a
		}
	}
	return nil
}

// Card returns the card with the given id.
func (c *Config) Card(id string) *Card {
	for _, k := range c.Cards {
		if k.ID == id {
			return k
		}
	}
	return nil
}

// Resolve returns the agency with the given id, or the agency of the card
// with the given id.
func (c *Config) Resolve(id string) *Agency {
	if a := c.Agency(id); a != nil {
		return a
	}
	if k := c.Card(id); k != nil {
		return c.Agency(k.Agency)
	}
	return nil
}

// SelectAIDs returns every SELECT AID mentioned in the config.
func (c *Config) SelectAIDs() []string {
	var out []string
	for _, k := range c.Cards {
		out = append(out, k.Match.SelectAIDs...)
	}
	return out
}

// Identify returns the card for a fingerprint, its agency and the rule that
// matched, or nils. Rules are tried from most to least specific: UID,
// DESFire AID, Calypso network, SELECT AID, chip family.
func (c *Config) Identify(fp card.Fingerprint) (*Card, *Agency, string) {
	k, why := c.identify(fp)
	if k == nil {
		return nil, nil, ""
	}
	return k, c.Agency(k.Agency), why
}

func (c *Config) identify(fp card.Fingerprint) (*Card, string) {
	for _, k := range c.Cards {
		if fp.UID != "" && containsFold(k.Match.UIDs, fp.UID) {
			return k, "uid " + fp.UID
		}
	}
	for _, k := range c.Cards {
		for _, aid := range fp.DESFireAIDs {
			if containsFold(k.Match.DESFireAIDs, aid) {
				return k, "desfire aid " + aid
			}
		}
	}
	for _, k := range c.Cards {
		for _, pre := range k.Match.CalypsoEnvs {
			if fp.CalypsoEnv != "" && strings.HasPrefix(fp.CalypsoEnv, strings.ToUpper(pre)) {
				return k, "calypso env " + pre
			}
		}
	}
	for _, k := range c.Cards {
		for _, aid := range fp.SelectAIDs {
			if containsFold(k.Match.SelectAIDs, aid) {
				return k, "select aid " + aid
			}
		}
	}
	for _, k := range c.Cards {
		if containsFold(k.Match.Families, fp.Family) {
			return k, "family " + fp.Family
		}
	}
	return nil, ""
}

// Enroll adds the fingerprint's UID to the card's match list, removing it
// from any other card.
func (c *Config) Enroll(id string, fp card.Fingerprint) error {
	target := c.Card(id)
	if target == nil {
		return fmt.Errorf("unknown card %q", id)
	}
	if fp.UID == "" {
		return fmt.Errorf("card has no UID to enroll")
	}
	for _, k := range c.Cards {
		k.Match.UIDs = slices.DeleteFunc(k.Match.UIDs, func(u string) bool { return strings.EqualFold(u, fp.UID) })
	}
	target.Match.UIDs = append(target.Match.UIDs, fp.UID)
	return nil
}

func containsFold(list []string, s string) bool {
	return slices.ContainsFunc(list, func(x string) bool { return strings.EqualFold(x, s) })
}
