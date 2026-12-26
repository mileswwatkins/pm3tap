// pm3tap turns a PROXmobil3 validator into a multi-agency transit card
// "validator": tap a card, see the agency's payment-accepted screen and hear
// its chime.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"image"
	"log"
	"math/rand/v2"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/mileswwatkins/pm3tap/internal/audio"
	"github.com/mileswwatkins/pm3tap/internal/card"
	"github.com/mileswwatkins/pm3tap/internal/display"
	"github.com/mileswwatkins/pm3tap/internal/ipp"
	"github.com/mileswwatkins/pm3tap/internal/rules"
	"github.com/mileswwatkins/pm3tap/internal/watchdog"
)

const usage = `usage: pm3tap <command> [flags]

commands:
  run              main loop: tap a card, show its agency's accepted screen, play its chime
  probe            log everything the reader reports for each tap (for writing rules)
  enroll <card>    tap a card to register its UID to a card in cards.json
  show <id>        draw an agency's screen; <id> is an agency or card id, "idle" (a random
                   idle screen), "idle:<id>" (that agency's idle screen), "unknown" or
                   "debug" (shown on the PM3 when a card rests on the reader for 10 s)
  play <id>        play an agency's chime; <id> is an agency or card id
  preview          render every agency's screen to PNG files (works off-device)

common flags (after the command):
`

type common struct {
	config     string
	cards      string
	port       string
	fb         string
	wdPort     string
	noWatchdog bool
}

func (c *common) register(fs *flag.FlagSet) {
	exe, _ := os.Executable()
	def := filepath.Join(filepath.Dir(exe), "agencies.json")
	fs.StringVar(&c.config, "config", def, "agencies and settings file")
	fs.StringVar(&c.cards, "cards", "", "cards file (default: cards.json beside -config)")
	fs.StringVar(&c.port, "port", "/dev/ttymxc3", "cVEND reader serial port")
	fs.StringVar(&c.fb, "fb", "/dev/fb0", "framebuffer device")
	fs.StringVar(&c.wdPort, "watchdog-port", "/dev/ttymxc2", "PIC32 watchdog serial port")
	fs.BoolVar(&c.noWatchdog, "no-watchdog", false, "don't feed the PIC32 watchdog")
}

func main() {
	log.SetFlags(log.Ltime | log.Lmicroseconds)
	if len(os.Args) < 2 {
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	cmd, args := os.Args[1], os.Args[2:]
	var c common
	fs := flag.NewFlagSet(cmd, flag.ExitOnError)
	c.register(fs)
	var err error
	switch cmd {
	case "run":
		hold := fs.Duration("hold", 2*time.Second, "how long to show the agency screen")
		tapLog := fs.String("log", "", "append fingerprints of every tap to this file (JSON lines)")
		trace := fs.String("trace", "", "append every reader frame (but heartbeats) to this file")
		fs.Parse(args)
		err = cmdRun(c, *hold, *tapLog, *trace)
	case "probe":
		funcs := fs.String("funcs", "6", "reader handlers (ProxCardFunction types) to enable; the rest are disabled")
		out := fs.String("log", "probe.log", "append results to this file")
		fs.Parse(args)
		err = cmdProbe(c, *funcs, *out)
	case "enroll":
		fs.Parse(args)
		if fs.NArg() != 1 {
			log.Fatal("usage: pm3tap enroll <card-id>")
		}
		err = cmdEnroll(c, fs.Arg(0))
	case "show":
		png := fs.String("png", "", "write to this PNG file instead of the display")
		fs.Parse(args)
		if fs.NArg() != 1 {
			log.Fatal("usage: pm3tap show <agency-id|card-id|idle|idle:<agency-id>|unknown|debug>")
		}
		err = cmdShow(c, fs.Arg(0), *png)
	case "play":
		fs.Parse(args)
		if fs.NArg() != 1 {
			log.Fatal("usage: pm3tap play <agency-id|card-id>")
		}
		err = cmdPlay(c, fs.Arg(0))
	case "preview":
		out := fs.String("out", "preview", "output directory")
		fs.Parse(args)
		err = cmdPreview(c, *out)
	default:
		fmt.Fprint(os.Stderr, usage)
		fs.PrintDefaults()
		os.Exit(2)
	}
	if err != nil {
		log.Fatal(err)
	}
}

func (c common) load() (*rules.Config, error) {
	cards := c.cards
	if cards == "" {
		cards = filepath.Join(filepath.Dir(c.config), "cards.json")
	}
	return rules.Load(c.config, cards)
}

// startWatchdog feeds the PIC32 watchdog from now on. Commands that stay up
// call it first thing: `run` renders for about a minute before it is ready,
// as long as an unfed watchdog waits before rebooting the unit.
func (c common) startWatchdog() error {
	if c.noWatchdog {
		return nil
	}
	if err := watchdog.Start(c.wdPort, 20*time.Second); err != nil {
		return fmt.Errorf("watchdog: %w", err)
	}
	return nil
}

func openReader(c common, enable []int) (*ipp.Reader, error) {
	port, err := ipp.OpenSerial(c.port)
	if err != nil {
		return nil, err
	}
	r := ipp.NewReader(port)
	log.Printf("waiting for reader on %s", c.port)
	if err := r.Init(enable, otherFuncs(enable)); err != nil {
		return nil, err
	}
	log.Printf("reader ready")
	return r, nil
}

// runFuncs are the reader handlers enabled in normal operation. Only the
// generic ISO handler: the others (configured by the unit's original
// agency) silently swallow cards they don't recognise. With it alone,
// MIFARE Classic cards arrive as UnhandledCard events, which is fine.
var runFuncs = []int{ipp.FuncISO}

// otherFuncs returns every known handler not in enable, so it can be
// switched off explicitly (the reader remembers settings across restarts).
func otherFuncs(enable []int) []int {
	var out []int
	for fn := ipp.FuncVdvKa; fn <= ipp.FuncUltralightC; fn++ {
		if !slices.Contains(enable, fn) {
			out = append(out, fn)
		}
	}
	return out
}

// memLimit is the soft memory limit pm3tap runs under (see cmdRun).
const memLimit = 300 << 20

// logMem logs the Go heap and total memory obtained from the system.
func logMem(when string) {
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	log.Printf("memory %s: heap %d MB in use, %d MB from system (limit %d MB)",
		when, m.HeapAlloc>>20, m.Sys>>20, memLimit>>20)
}

func cmdRun(c common, hold time.Duration, tapLog, trace string) error {
	if err := c.startWatchdog(); err != nil {
		return err
	}
	cfg, err := c.load()
	if err != nil {
		return err
	}
	fb, err := display.Open(c.fb)
	if err != nil {
		return err
	}
	// The pre-rendered screens below keep ~240 MB live on a unit with
	// ~500 MB of RAM and no swap. Go's default collector lets the heap
	// grow to twice the live size before collecting, so a burst of taps
	// (each rendering a new idle screen) could exhaust memory, freezing
	// the unit until the watchdog reboots it. The limit makes it collect
	// well before that.
	debug.SetMemoryLimit(memLimit)
	// Pre-render every screen so a tap is answered instantly.
	frames := map[string][]byte{}
	for _, a := range cfg.Agencies {
		frames[a.ID] = display.ToBGRX(agencyScreen(cfg, a))
	}
	// The idle screen rotates at random among agencies with an idle.png.
	// These are pre-rendered too (1.5 MB each): rendering one takes ~1.3 s
	// and ~25 MB of scratch memory, and rendering them after taps let a
	// quick run of taps pile up renders until memory ran out.
	rng := rand.New(rand.NewPCG(uint64(time.Now().UnixNano()), 0))
	idleSet := cfg.IdleAgencies()
	idleFrames := map[*rules.Agency][]byte{}
	for _, a := range idleSet {
		idleFrames[a] = display.ToBGRX(idleScreen(cfg, a))
	}
	idleFrame := func(a *rules.Agency) []byte {
		f, ok := idleFrames[a]
		if !ok { // only the fallback screen, when no agency has an idle.png
			f = display.ToBGRX(idleScreen(cfg, a))
			idleFrames[a] = f
		}
		return f
	}
	// Return the rendering's scratch memory to the system.
	debug.FreeOSMemory()
	logMem("after pre-rendering")
	idleAgency := rules.NextIdle(idleSet, nil, rng)
	idle := idleFrame(idleAgency)
	nextRotate := time.Now().Add(cfg.IdlePeriod())
	if idleAgency != nil {
		log.Printf("idle -> %s (%d in rotation, every %v)", idleAgency.ID, len(idleSet), cfg.IdlePeriod())
	}
	fb.Show(display.ToBGRX(messageScreen("STARTING", "waiting for card reader")))

	vol := cfg.Volume
	if vol == "" {
		vol = "65%"
	}
	audio.Init(vol, cfg.AudioRateHz)
	var player audio.Player

	r, err := openReader(c, runFuncs)
	if err != nil {
		return err
	}
	if trace != "" {
		tf, err := os.OpenFile(trace, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0644)
		if err != nil {
			return err
		}
		defer tf.Close()
		r.Trace = func(out bool, f ipp.Frame) {
			if f.Type == ipp.MsgHeartbeat {
				return
			}
			dir := "<-"
			if out {
				dir = "->"
			}
			fmt.Fprintf(tf, "%s %s %s\n", time.Now().Format("15:04:05.000"), dir, f)
		}
	}
	opt := card.Options{SelectAIDs: cfg.SelectAIDs()}

	// last is how the reader reported the previous card (card.Quick: its
	// UID, empty for type-B cards, and family), lastRelease when it was let go.
	var last card.Fingerprint
	var lastRelease time.Time
	same := func(q card.Fingerprint) bool { return sameCard(q, last, time.Since(lastRelease)) }
	// An ISO card resting on the reader for debugHold opens the debug
	// screen, which stays (in place of the idle screen, and with rotation
	// paused) until a different card is tapped; debugUID is the card that
	// opened it, "" when it is closed.
	var debugUID string
	// The debug screen shows the time to the minute, so it is rendered
	// again only when that changes (not on every 5 s wait), and the unknown
	// screen is kept for the last unknown card: rendering on the tap path
	// costs memory on a unit without much (see memLimit).
	var debugFrame []byte
	var debugMinute time.Time
	var unknownKey string
	var unknownFrame []byte
	showIdle := func() {
		if debugUID != "" {
			if now := time.Now(); debugFrame == nil || !now.Truncate(time.Minute).Equal(debugMinute) {
				debugFrame = display.ToBGRX(debugScreen(now))
				debugMinute = now.Truncate(time.Minute)
			}
			fb.Show(debugFrame)
			return
		}
		debugFrame = nil
		if len(idleSet) > 1 && !time.Now().Before(nextRotate) {
			idleAgency = rules.NextIdle(idleSet, idleAgency, rng)
			idle = idleFrame(idleAgency)
			nextRotate = time.Now().Add(cfg.IdlePeriod())
			log.Printf("idle -> %s", idleAgency.ID)
			logMem("at idle rotation")
		}
		fb.Show(idle)
	}
	// next is a card tapped while the previous tap's screen was still up,
	// to be handled straight away.
	var next *ipp.Frame
	// reinit is set when the reader's handlers need setting up again: the
	// reader can restart on its own (beeping) and come back with its
	// defaults, which leave ISO cards arriving as UnhandledCard so that
	// cards recognised by talking to them (not by UID) stop working.
	reinit := false
	for {
		// Not while a card is waiting (Init would abort its session): the
		// reader is set up again once that card has been handled.
		if next == nil && (reinit || r.Restarted()) {
			log.Printf("reader handlers lost (reader restarted?); setting them up again")
			if err := r.Init(runFuncs, otherFuncs(runFuncs)); err != nil {
				return err
			}
			log.Printf("reader ready")
			reinit = false
		}
		var ev ipp.Frame
		if next != nil {
			ev, next = *next, nil
		} else {
			showIdle()
			r.LEDs(ipp.LEDNFCLogo)
			ev, err = r.WaitForCard(5 * time.Second)
			if err == ipp.ErrTimeout {
				// Also re-arm, in case the reader is waiting on a card we
				// never saw. After a quick run of taps the reader can stop
				// reporting cards until this, so it comes every 5 s.
				r.AbortCard()
				r.Ping()
				continue
			} else if err != nil {
				return err
			}
		}
		start := time.Now()
		q := card.Quick(ev)
		if ev.Type == ipp.MsgUnhandledCard && q.Family == card.FamilyISODEP {
			// With the ISO handler on, these come as ISORead instead.
			reinit = true
		}

		// Taps are accepted as soon as the idle screen is back, except for a
		// card left on the reader: it is re-detected straight after each
		// release, so the same card turning up again within stillOn of the
		// last release counts as still present. The window slides with each
		// re-detection, so a resting card stays quiet until it is lifted.
		// Measured on the PM3 (Dec 2026): a resting card comes back 70-116
		// ms after release, ISO and MIFARE Classic alike, so a quick
		// lift-and-retap of the same card within stillOn is ignored too.
		// Checked on the report itself, before talking to the card, which
		// for an unenrolled card takes longer than stillOn.
		if time.Since(lastRelease) < stillOn && same(q) {
			log.Printf("uid=%s still on the reader (%v after release)", q.UID, time.Since(lastRelease).Round(time.Millisecond))
			r.Release()
			lastRelease = time.Now()
			continue
		}
		last = q

		// An enrolled card is recognised from its UID alone; only talk to
		// the card when that isn't enough.
		fp := q
		if k, _, why := cfg.Identify(fp); k == nil || !strings.HasPrefix(why, "uid") {
			fp = card.Identify(r, ev, opt)
		}

		if debugUID != "" {
			if fp.UID == debugUID {
				// the card that opened the debug screen, tapped again:
				// keep showing it
				r.Release()
				lastRelease = time.Now()
				continue
			}
			debugUID = ""
			log.Printf("debug screen off (uid=%s tapped)", fp.UID)
		}

		k, a, why := cfg.Identify(fp)
		logTap(tapLog, fp, k, why)
		var shown time.Time
		if k != nil {
			fb.Show(frames[a.ID])
			shown = time.Now()
			chime := cfg.ChimePath(a)
			player.Play(chime)
			r.LEDs(ipp.LEDAllGreen | ipp.LEDNFCLogo)
			if chime == "" && !a.Silent {
				r.Buzzer(1800, 150)
			}
			since := ""
			if !lastRelease.IsZero() {
				since = fmt.Sprintf(" (%v after last release)", start.Sub(lastRelease).Round(time.Millisecond))
			}
			log.Printf("%s -> %s (%s) uid=%s in %v%s", k.Name, a.Name, why, fp.UID, time.Since(start).Round(time.Millisecond), since)
			// Afterwards, show this agency's idle screen if it has one,
			// otherwise another random one; the rotation timer restarts.
			if next := rules.IdleAfterTap(idleSet, idleAgency, a, rng); next != nil && next != idleAgency {
				idleAgency = next
				idle = idleFrame(idleAgency)
				log.Printf("idle -> %s (after tap)", idleAgency.ID)
			}
			nextRotate = time.Now().Add(cfg.IdlePeriod())
		} else {
			if key := fp.Family + " " + fp.UID; key != unknownKey || unknownFrame == nil {
				unknownKey, unknownFrame = key, display.ToBGRX(unknownScreen(fp.UID, fp.Family))
			}
			fb.Show(unknownFrame)
			shown = time.Now()
			r.LEDs(ipp.LEDRed | ipp.LEDAmber)
			if cfg.UnknownChime != "" {
				player.Play(cfg.Asset(cfg.UnknownChime))
			} else {
				r.Buzzer(300, 400)
			}
			log.Printf("unknown card family=%s uid=%s", fp.Family, fp.UID)
		}
		// The tap's screen stays up for hold, counted from when it appeared
		// (so preparing the next idle screen doesn't lengthen it), and for
		// an ISO card for as long as the card stays on the reader. The
		// reader reports a resting card only once per session, so to time
		// that, release it over and over: while it rests on the reader it is
		// reported again ~100 ms after each release, so no report within
		// stillOn means it was lifted. The reader listens all the while, so
		// a different card is handled at once.
		//
		// Don't ask the card with an APDU instead: once it is lifted, the
		// reader waits out the card's own timeout (0.3 s for most, 2.1 s
		// for some, measured Dec 2026), ignoring AbortCard and every other
		// card meanwhile. Some cards also refuse every APDU.
		//
		// The reader sometimes stops reporting a resting card after a
		// release (Valley Metro nearly always), which then gets the plain
		// hold. MIFARE Classic cards always do: they are reported again
		// only a few times.
		deadline := shown.Add(hold)
		iso := ev.Type == ipp.MsgISORead
		for {
			r.Release()
			lastRelease = time.Now()
			wait := time.Until(deadline)
			if iso {
				wait = max(wait, stillOn)
			}
			if wait <= 0 {
				break
			}
			ev2, err := r.WaitForCard(wait)
			if err == ipp.ErrTimeout {
				break
			} else if err != nil {
				return err
			}
			if !same(card.Quick(ev2)) {
				next = &ev2
				break
			}
			if iso && time.Since(start) >= debugHold {
				debugUID = fp.UID
				if debugUID == "" {
					debugUID = "?"
				}
				log.Printf("debug screen on (uid=%s held %v)", fp.UID, time.Since(start).Round(time.Second))
				showIdle()
				r.Release()
				lastRelease = time.Now()
				break
			}
		}
		log.Printf("done with uid=%s, last released %v after tap", fp.UID, lastRelease.Sub(start).Round(time.Millisecond))
	}
}

// stillOn is how soon after a release a card must be reported again to count
// as never having left the reader: see where it is used.
const stillOn = 300 * time.Millisecond

// sameCard reports whether a card report q is the card last released, since
// ago: the same UID, or, for cards without a lasting one, the same family
// re-reported within stillOn. Those are type-B cards (no UID until they are
// asked for one) and phones and others that make up a UID for each session
// (4 bytes starting 08, by ISO 14443-3).
func sameCard(q, last card.Fingerprint, since time.Duration) bool {
	if q.Family != last.Family {
		return false
	}
	lasting := func(uid string) bool {
		return uid != "" && !(len(uid) == 8 && strings.HasPrefix(uid, "08"))
	}
	if lasting(q.UID) || lasting(last.UID) {
		return q.UID == last.UID
	}
	return since < stillOn
}

type tapRecord struct {
	card.Fingerprint
	Card   string `json:"card,omitempty"`
	Agency string `json:"agency,omitempty"`
	Rule   string `json:"rule,omitempty"`
}

func logTap(path string, fp card.Fingerprint, k *rules.Card, why string) {
	rec := tapRecord{Fingerprint: fp, Rule: why}
	if k != nil {
		rec.Card, rec.Agency = k.ID, k.Agency
	}
	b, _ := json.Marshal(rec)
	log.Printf("tap %s", b)
	if path == "" {
		return
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0644)
	if err != nil {
		log.Printf("tap log: %v", err)
		return
	}
	defer f.Close()
	f.Write(append(b, '\n'))
}

func cmdProbe(c common, funcList, out string) error {
	if err := c.startWatchdog(); err != nil {
		return err
	}
	var funcs []int
	for _, s := range strings.Split(funcList, ",") {
		n, err := strconv.Atoi(strings.TrimSpace(s))
		if err != nil {
			return fmt.Errorf("bad -funcs: %w", err)
		}
		funcs = append(funcs, n)
	}
	logf, err := os.OpenFile(out, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0644)
	if err != nil {
		return err
	}
	defer logf.Close()
	emit := func(format string, args ...any) {
		line := fmt.Sprintf(format, args...)
		fmt.Println(line)
		fmt.Fprintln(logf, line)
	}

	var extra []string
	if cfg, err := c.load(); err == nil {
		extra = cfg.SelectAIDs()
	}
	fb, _ := display.Open(c.fb)
	show := func(img *image.RGBA) {
		if fb != nil {
			fb.Show(display.ToBGRX(img))
		}
	}
	show(messageScreen("PROBE", "waiting for card reader"))

	port, err := ipp.OpenSerial(c.port)
	if err != nil {
		return err
	}
	r := ipp.NewReader(port)
	r.Trace = func(isOut bool, f ipp.Frame) {
		if f.Type == ipp.MsgHeartbeat {
			return
		}
		dir := "<-"
		if isOut {
			dir = "->"
		}
		emit("%s %s %s", time.Now().Format("15:04:05.000"), dir, f)
	}
	disable := otherFuncs(funcs)
	if err := r.Init(funcs, disable); err != nil {
		return err
	}
	emit("# probe started, enabled %v, disabled %v; tap cards", funcs, disable)
	var lastRelease time.Time
	for {
		show(messageScreen("PROBE", "tap a card"))
		ev, err := r.WaitForCard(25 * time.Second)
		if err == ipp.ErrTimeout {
			// Also re-arm, in case the reader is waiting on a card we
			// never saw.
			r.AbortCard()
			r.Ping()
			continue
		} else if err != nil {
			return err
		}
		if time.Since(lastRelease) < 1500*time.Millisecond {
			// The card that was just read is still on the reader and has
			// been reported again: release it quietly. (lastRelease is not
			// updated, so a card held on the reader is read again after
			// 1.5 s rather than being ignored forever.)
			r.Release()
			continue
		}
		fp := card.Identify(r, ev, card.Options{SelectAIDs: extra, Thorough: true})
		b, _ := json.Marshal(fp)
		emit("FINGERPRINT %s", b)
		show(messageScreen(strings.ToUpper(fp.Family), fp.UID, strings.Join(append(fp.DESFireAIDs, fp.SelectAIDs...), " ")))
		r.Buzzer(1500, 80)
		time.Sleep(2 * time.Second)
		r.Release()
		lastRelease = time.Now()
	}
}

func cmdEnroll(c common, id string) error {
	if err := c.startWatchdog(); err != nil {
		return err
	}
	cfg, err := c.load()
	if err != nil {
		return err
	}
	k := cfg.Card(id)
	if k == nil {
		return fmt.Errorf("no card %q in the cards file", id)
	}
	a := cfg.Agency(k.Agency)
	fb, err := display.Open(c.fb)
	if err != nil {
		return err
	}
	fb.Show(display.ToBGRX(messageScreen("ENROLL", strings.ToUpper(k.Name), "waiting for card reader")))
	r, err := openReader(c, runFuncs)
	if err != nil {
		return err
	}
	fb.Show(display.ToBGRX(messageScreen("ENROLL", strings.ToUpper(k.Name), "tap the card")))
	// Wait in short steps, re-arming the reader after each, as cmdRun
	// does: left alone, the reader can stop reporting cards.
	var ev ipp.Frame
	for give := time.Now().Add(2 * time.Minute); ; {
		ev, err = r.WaitForCard(5 * time.Second)
		if err == nil {
			break
		}
		if err != ipp.ErrTimeout || time.Now().After(give) {
			return err
		}
		r.AbortCard()
		r.Ping()
	}
	fp := card.Identify(r, ev, card.Options{SelectAIDs: cfg.SelectAIDs()})
	b, _ := json.Marshal(fp)
	log.Printf("fingerprint %s", b)
	if err := cfg.Enroll(id, fp); err != nil {
		return err
	}
	if err := cfg.Save(); err != nil {
		return err
	}
	log.Printf("enrolled %s to %s", fp.UID, k.Name)
	fb.Show(display.ToBGRX(agencyScreen(cfg, a)))
	audio.Init(orDefault(cfg.Volume, "65%"), cfg.AudioRateHz)
	if chime := cfg.ChimePath(a); chime != "" {
		audio.PlayWait(chime)
	} else if a.Silent {
		time.Sleep(time.Second)
	} else {
		r.Buzzer(1800, 150)
		time.Sleep(time.Second)
	}
	r.Release()
	return nil
}

func screenFor(cfg *rules.Config, id string) (*image.RGBA, error) {
	switch id {
	case "idle":
		// a random one from the rotation
		set := cfg.IdleAgencies()
		return idleScreen(cfg, rules.NextIdle(set, nil, rand.New(rand.NewPCG(uint64(time.Now().UnixNano()), 0)))), nil
	case "debug":
		return debugScreen(time.Now()), nil
	case "unknown":
		return unknownScreen("04A1B2C3D4E5F6", "desfire"), nil
	}
	if aid, ok := strings.CutPrefix(id, "idle:"); ok {
		a := cfg.Resolve(aid)
		if a == nil {
			return nil, fmt.Errorf("no agency or card %q", aid)
		}
		if cfg.IdlePath(a) == "" {
			return nil, fmt.Errorf("%s has no idle screen", a.ID)
		}
		return idleScreen(cfg, a), nil
	}
	a := cfg.Resolve(id)
	if a == nil {
		return nil, fmt.Errorf("no agency or card %q", id)
	}
	return agencyScreen(cfg, a), nil
}

func cmdShow(c common, id, png string) error {
	cfg, err := c.load()
	if err != nil {
		return err
	}
	img, err := screenFor(cfg, id)
	if err != nil {
		return err
	}
	if png != "" {
		return display.SavePNG(png, img)
	}
	fb, err := display.Open(c.fb)
	if err != nil {
		return err
	}
	return fb.Show(display.ToBGRX(img))
}

func cmdPlay(c common, id string) error {
	cfg, err := c.load()
	if err != nil {
		return err
	}
	path := cfg.Asset(cfg.UnknownChime)
	if id != "unknown" {
		a := cfg.Resolve(id)
		if a == nil {
			return fmt.Errorf("no agency or card %q", id)
		}
		if a.Silent {
			log.Printf("%s is silent: its validators make no sound", a.ID)
			return nil
		}
		path = cfg.ChimePath(a)
	}
	if path == "" {
		return fmt.Errorf("%s has no chime", id)
	}
	audio.Init(orDefault(cfg.Volume, "65%"), cfg.AudioRateHz)
	return audio.PlayWait(path)
}

func cmdPreview(c common, out string) error {
	cfg, err := c.load()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(out, 0755); err != nil {
		return err
	}
	ids := []string{"unknown"}
	for _, a := range cfg.IdleAgencies() {
		ids = append(ids, "idle:"+a.ID)
	}
	for _, a := range cfg.Agencies {
		ids = append(ids, a.ID)
		if _, err := os.Stat(cfg.ScreenPath(a)); err != nil {
			log.Printf("note: %s has no accepted screen", a.ID)
		}
		if cfg.ChimePath(a) == "" && !a.Silent {
			log.Printf("note: %s has no chime", a.ID)
		}
	}
	// the fallback idle screen, shown when no agency has an idle.png
	if err := display.SavePNG(filepath.Join(out, "idle.png"), idleScreen(cfg, nil)); err != nil {
		return err
	}
	fmt.Println(filepath.Join(out, "idle.png"))
	for _, id := range ids {
		img, err := screenFor(cfg, id)
		if err != nil {
			return err
		}
		p := filepath.Join(out, strings.Replace(id, ":", "-", 1)+".png")
		if err := display.SavePNG(p, img); err != nil {
			return err
		}
		fmt.Println(p)
	}
	return nil
}

func orDefault(s, def string) string {
	if s == "" {
		return def
	}
	return s
}
