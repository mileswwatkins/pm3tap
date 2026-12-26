// Package card collects a "fingerprint" of a presented card: its UID, chip
// family and whatever application identifiers can be read without keys.
package card

import (
	"bytes"
	"encoding/hex"
	"fmt"
	"strings"
	"time"

	"github.com/mileswwatkins/pm3tap/internal/ipp"
)

// Families reported in Fingerprint.Family.
const (
	FamilyDESFire    = "desfire"
	FamilyISO        = "iso14443a"
	FamilyUltralight = "ultralight"
	FamilyUnhandled  = "unhandled"
	// Families derived from SAK on cards the reader passes through as
	// "unhandled".
	FamilyMifareClassic = "mifare_classic"
	FamilyISODEP        = "iso_dep"
	FamilyType2         = "type2" // Ultralight / NTAG
)

// Well-known ISO 7816 application IDs (hex).
const (
	AIDPPSE      = "325041592E5359532E4444463031" // "2PAY.SYS.DDF01" (EMV contactless)
	AIDKSX6924   = "D4100000030001"               // KS X 6924 transit application
	AIDKSX6924b  = "D4100000140001"
	AIDCalypso   = "315449432E494341"     // "1TIC.ICA" (Calypso)
	AIDIntercode = "A0000004040125090101" // Intercode (some cards answer only this)
	// MarkerCEPAS is added to SelectAIDs for cards that answer a CEPAS
	// purse read. CEPAS has no AID.
	MarkerCEPAS = "CEPAS"
)

// DefaultSelectAIDs are always tried on ISO-DEP cards.
var DefaultSelectAIDs = []string{AIDPPSE, AIDKSX6924, AIDKSX6924b}

// Fingerprint is everything we learned about one tap.
type Fingerprint struct {
	Time        time.Time `json:"time"`
	Event       string    `json:"event"`
	Family      string    `json:"family"`
	UID         string    `json:"uid"`
	ATQA        string    `json:"atqa,omitempty"`
	SAK         string    `json:"sak,omitempty"`
	EventData   string    `json:"event_data"`
	DESFireVer  string    `json:"desfire_version,omitempty"`
	DESFireAIDs []string  `json:"desfire_aids,omitempty"`
	SelectAIDs  []string  `json:"select_aids,omitempty"`
	// CalypsoEnv is the Calypso environment record (hex), which starts with
	// the network's country and operator codes.
	CalypsoEnv string   `json:"calypso_env,omitempty"`
	Notes      []string `json:"notes,omitempty"`
}

// Options control how much probing Identify does.
type Options struct {
	// SelectAIDs are tried with ISO SELECT (in addition to DefaultSelectAIDs).
	SelectAIDs []string
	// Thorough also tries alternate paths (wrapped DESFire APDUs on ISO
	// cards, native DESFire on everything). Used by the probe command.
	Thorough bool
	// APDU overrides the APDU wrapping (nil = ipp.DefaultAPDUFormat).
	APDU *ipp.APDUFormat
	// Settle is how long to wait after the card is reported before talking
	// to it: the reader runs its own checks on a new card first, and
	// requests sent meanwhile fail on the RF side. 0 means 250 ms.
	Settle time.Duration
}

// Identify builds a fingerprint from the card-present event ev, talking to
// the card through r as needed.
func Identify(r *ipp.Reader, ev ipp.Frame, opt Options) Fingerprint {
	fp := Quick(ev)
	// Standard ISO requests first: a failed native DESFire command appears
	// to spoil the reader's ISO session for the rest of the tap.
	// Not for FamilyISODEP ("iso_dep"), outside the probe: UnhandledCard
	// sessions, which the reader has no ISO session for, so APDUs there
	// only waste time.
	if strings.HasPrefix(fp.Family, "iso") && (fp.Family != FamilyISODEP || opt.Thorough) {
		readISO(r, &fp, opt)
	}
	if fp.Family == FamilyDESFire || (opt.Thorough && len(fp.SelectAIDs) == 0 && len(fp.DESFireAIDs) == 0) {
		readDESFire(r, &fp)
	}
	return fp
}

// Quick builds a fingerprint from the card-present event alone (family,
// UID, ATQA/SAK), without talking to the card.
func Quick(ev ipp.Frame) Fingerprint {
	fp := Fingerprint{
		Time:      time.Now(),
		Event:     ipp.MsgName(ev.Type),
		EventData: hex.EncodeToString(ev.Payload),
	}
	p := ev.Payload
	switch ev.Type {
	case ipp.MsgDESFireRead:
		// 0C 00 00 00 <7-byte UID>
		fp.Family = FamilyDESFire
		if len(p) >= 11 {
			fp.UID = hexUp(p[4:11])
		}
	case ipp.MsgISORead:
		// <type> 05 <UID, 7 bytes zero padded> 00 00 00
		// Observed types: 0C = NXP DESFire-style (7-byte UID),
		// 01 = other ISO-DEP 14443-A, 04 = 14443-B (UID all zero).
		fp.Family = FamilyISO
		if len(p) >= 1 {
			fp.Family = fmt.Sprintf("iso:%02X", p[0])
		}
		if len(p) >= 9 {
			uid := isoUID(p[2:9])
			if !allZero(uid) {
				fp.UID = hexUp(uid)
			}
		}
	case ipp.MsgUltralightReply:
		// 00 00 <7-byte UID>
		fp.Family = FamilyUltralight
		if len(p) >= 9 {
			fp.UID = hexUp(p[2:9])
		}
	case ipp.MsgUnhandledCard:
		parseUnhandled(&fp, p)
	}

	return fp
}

// parseUnhandled decodes an UnhandledCard payload. Observed layout (21
// bytes, MIFARE Classic 1K):
//
//	00 06 | 12 x 00 | 12 34 56 78 | 04 00 | 08
//	type  | UID field, right-aligned (16 bytes) | ATQA (LE) | SAK
func parseUnhandled(fp *Fingerprint, p []byte) {
	fp.Family = FamilyUnhandled
	if len(p) >= 2 {
		fp.Family = FamilyUnhandled + ":" + hexUp(p[:2])
	}
	if len(p) < 21 {
		return
	}
	uid := p[2:18]
	for len(uid) > 4 && uid[0] == 0 {
		uid = uid[1:]
	}
	fp.UID = hexUp(uid)
	fp.ATQA = fmt.Sprintf("%02X%02X", p[19], p[18])
	sak := p[20]
	fp.SAK = fmt.Sprintf("%02X", sak)
	switch {
	case sak&0x20 != 0:
		fp.Family = FamilyISODEP
	case sak == 0x08 || sak == 0x18 || sak == 0x09 || sak == 0x88 || sak == 0x28 || sak == 0x38:
		fp.Family = FamilyMifareClassic
	case sak == 0x00:
		fp.Family = FamilyType2
	}
}

func readDESFire(r *ipp.Reader, fp *Fingerprint) {
	if ok, data, raw, err := r.DESFire([]byte{0x60}); err != nil {
		fp.note("desfire GetVersion: %v", err)
		return
	} else if !ok {
		fp.note("desfire GetVersion failed: %x", raw)
		return
	} else {
		fp.DESFireVer = hexUp(data)
		if fp.UID == "" && len(data) >= 21 {
			fp.UID = hexUp(data[14:21])
		}
	}
	// Select PICC level, then list applications.
	r.DESFire([]byte{0x5A, 0, 0, 0})
	ok, data, raw, err := r.DESFire([]byte{0x6A})
	switch {
	case err != nil:
		fp.note("desfire GetApplicationIDs: %v", err)
	case !ok:
		fp.note("desfire GetApplicationIDs failed: %x", raw)
	default:
		fp.DESFireAIDs = parseAIDs(data)
	}
}

func readISO(r *ipp.Reader, fp *Fingerprint, opt Options) {
	ft := ipp.DefaultAPDUFormat
	if opt.APDU != nil {
		ft = *opt.APDU
	}
	fp.note("apdu format %v", ft)
	// The RF exchange sometimes fails once (status 65) on a card that is
	// fine, so commands are retried. Some cards refuse every command that
	// way, and so does a card that has been lifted: once one has failed
	// every try, the rest get a single try until one is answered.
	const maxTries = 3
	tries := maxTries
	apdu := func(cla, ins, p1, p2 byte, data []byte, le uint16) (res ipp.APDUResult, err error) {
		for try := 1; ; try++ {
			res, err = r.APDUWith(ft, cla, ins, p1, p2, data, le)
			if err != nil {
				return res, err
			}
			if res.Status != 0x65 {
				tries = maxTries
				return res, nil
			}
			if try >= tries {
				tries = 1
				return res, nil
			}
			time.Sleep(150 * time.Millisecond)
		}
	}
	settle := opt.Settle
	if settle == 0 {
		settle = 250 * time.Millisecond
	}
	time.Sleep(settle)
	// ISO-wrapped DESFire GetApplicationIDs (no data, so it uses the
	// wrapping known to work). Non-DESFire cards answer 6D00. SW 91AF means
	// there are more IDs than fit in one answer (19): AF asks for the rest.
	res, err := apdu(0x90, 0x6A, 0x00, 0x00, nil, 0x100)
	var ids []byte
	for more := 0; err == nil && res.Status == 0 && res.SW == 0x91AF && more < 4; more++ {
		ids = append(ids, res.Data...)
		res, err = apdu(0x90, 0xAF, 0x00, 0x00, nil, 0x100)
	}
	if err == nil && res.Status == 0 && res.SW == 0x9100 {
		ids = append(ids, res.Data...)
	}
	// If a later part failed, the IDs read so far may still identify it.
	fp.DESFireAIDs = parseAIDs(ids)
	if len(ids) == 0 && opt.Thorough {
		fp.note("wrapped GetApplicationIDs: err=%v status=%02x sw=%04x data=%x", err, res.Status, res.SW, res.Data)
	}
	if err == nil && res.Status == 0x70 {
		fp.note("card gone")
		return
	}
	// A DESFire card: its AIDs say all there is to say.
	if len(fp.DESFireAIDs) > 0 && !opt.Thorough {
		return
	}
	aids := append(append([]string{}, DefaultSelectAIDs...), opt.SelectAIDs...)
	seen := map[string]bool{}
	for _, aid := range aids {
		aid = strings.ToUpper(aid)
		if seen[aid] {
			continue
		}
		seen[aid] = true
		b, err := hex.DecodeString(aid)
		if err != nil {
			continue
		}
		res, err := apdu(0x00, 0xA4, 0x04, 0x00, b, 0x100)
		if err != nil {
			fp.note("select %s: %v", aid, err)
			if res.Raw == nil {
				return // reader not answering APDUs; give up on this card
			}
			continue
		}
		if res.Status == 0 && (res.SW == 0x9000 || res.SW>>8 == 0x61) {
			fp.SelectAIDs = append(fp.SelectAIDs, aid)
		} else if opt.Thorough {
			fp.note("select %s: status=%02x sw=%04x data=%x", aid, res.Status, res.SW, res.Data)
		}
	}
	if len(fp.DESFireAIDs) == 0 {
		if !readCalypso(apdu, fp, opt) {
			readCEPAS(apdu, fp, opt)
		}
	}
}

type apduFunc func(cla, ins, p1, p2 byte, data []byte, le uint16) (ipp.APDUResult, error)

// readCalypso selects the Calypso application. On success the card's
// Calypso serial number becomes its UID (type-B cards have no usable one)
// and the environment record, which identifies the network, is read.
func readCalypso(apdu apduFunc, fp *Fingerprint, opt Options) bool {
	var res ipp.APDUResult
	var err error
	found := ""
	for _, a := range []string{AIDCalypso, AIDIntercode} {
		aid, _ := hex.DecodeString(a)
		res, err = apdu(0x00, 0xA4, 0x04, 0x00, aid, 0x100)
		if err == nil && res.Status == 0 && (res.SW == 0x9000 || res.SW>>8 == 0x61) {
			found = a
			break
		}
		if opt.Thorough {
			fp.note("calypso select %s: err=%v status=%02x sw=%04x", a, err, res.Status, res.SW)
		}
	}
	if found == "" {
		return false
	}
	fp.SelectAIDs = append(fp.SelectAIDs, found)
	fp.note("calypso fci %x", res.Data)
	// The serial number is tag C7 in the FCI's proprietary template.
	if i := bytes.Index(res.Data, []byte{0xC7, 0x08}); i >= 0 && i+10 <= len(res.Data) && fp.UID == "" {
		fp.UID = hexUp(res.Data[i+2 : i+10])
	}
	// READ RECORD 1 of the environment file (SFI 07). Older cards want
	// CLA 94.
	for _, cla := range []byte{0x00, 0x94} {
		res, err = apdu(cla, 0xB2, 0x01, 0x07<<3|0x04, nil, 0x1D)
		if err == nil && res.Status == 0 && res.SW == 0x9000 {
			fp.CalypsoEnv = hexUp(res.Data)
			break
		}
		fp.note("calypso env cla %02x: err=%v status=%02x sw=%04x", cla, err, res.Status, res.SW)
	}
	return true
}

// readCEPAS reads purse 3 of a CEPAS card; its card number (CAN) becomes
// the card's UID.
func readCEPAS(apdu apduFunc, fp *Fingerprint, opt Options) {
	res, err := apdu(0x90, 0x32, 0x03, 0x00, nil, 0x100)
	if err != nil || res.Status != 0 || res.SW != 0x9000 || len(res.Data) < 16 {
		if opt.Thorough {
			fp.note("cepas purse: err=%v status=%02x sw=%04x data=%x", err, res.Status, res.SW, res.Data)
		}
		return
	}
	fp.SelectAIDs = append(fp.SelectAIDs, MarkerCEPAS)
	if fp.UID == "" {
		fp.UID = hexUp(res.Data[8:16])
	}
}

// parseAIDs converts DESFire's 3-byte little-endian AIDs into big-endian hex
// strings as conventionally written (e.g. Clipper "9011F2").
func parseAIDs(data []byte) []string {
	var out []string
	for i := 0; i+3 <= len(data); i += 3 {
		out = append(out, fmt.Sprintf("%02X%02X%02X", data[i+2], data[i+1], data[i]))
	}
	return out
}

func (fp *Fingerprint) note(format string, args ...any) {
	fp.Notes = append(fp.Notes, fmt.Sprintf(format, args...))
}

func hexUp(b []byte) string { return strings.ToUpper(hex.EncodeToString(b)) }

func allZero(b []byte) bool {
	for _, x := range b {
		if x != 0 {
			return false
		}
	}
	return true
}

// isoUID takes the UID from ISORead's 7-byte, zero-padded field. ISO
// 14443-A UIDs are 4 or 7 bytes long: a 4-byte UID leaves the last three
// bytes zero; a 7-byte one is kept whole, even if it ends in 00, so it
// matches what the DESFire handler reports for the same card.
func isoUID(b []byte) []byte {
	if allZero(b[4:]) {
		return b[:4]
	}
	return b
}
