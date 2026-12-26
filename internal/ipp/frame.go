// Package ipp implements the FEIG cVEND "IPP" serial protocol spoken by the
// contactless reader inside the PROXmobil3, as documented at
// https://wiki.pm3.dev/cvend.
//
// Frame layout:
//
//	0     sync    0xBC
//	1     seq     sender's counter (1..255)
//	2     replyTo 0 for unsolicited frames, else seq of the request answered
//	3     type    message type; bit 7 set => CRC-32 trailer present
//	4..5  len     payload length, big-endian
//	6     hdrCRC  CRC-8/Maxim over bytes 0..5
//	7..   payload
//	+4    CRC-32/JAMCRC over payload, little-endian (only if type >= 0x80)
package ipp

import (
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"hash/crc32"
)

const (
	Sync      = 0xBC
	headerLen = 7
)

// Message types.
const (
	MsgVersion          = 0x02
	MsgVersionReply     = 0x03
	MsgStatus           = 0x04
	MsgStatusReply      = 0x05
	MsgHeartbeat        = 0x07
	MsgStartup          = 0x0F
	MsgLED              = 0x20
	MsgBuzzer           = 0x22
	MsgCardRelease      = 0x32
	MsgAbortCard        = 0x46
	MsgISORead          = 0xB1
	MsgISOCardRelease   = 0xB3
	MsgAPDUProx         = 0xB4
	MsgAPDUProxReply    = 0xB5
	MsgDESFireRead      = 0xB9
	MsgDESFireRemoved   = 0xBB
	MsgDESFireCmd       = 0xBC
	MsgDESFireCmdReply  = 0xBD
	MsgUnhandledCard    = 0xBE
	MsgCardConfig       = 0xD1
	MsgUltralightCmd    = 0xD4
	MsgUltralightReply  = 0xD5
	MsgProxCardFunc     = 0xE4
	MsgProxCardFuncResp = 0xE5
	MsgLog              = 0xED
)

// ProxCardFunction numbers (0xE4).
const (
	FuncVdvKa         = 4
	FuncMifareClassic = 5
	FuncISO           = 6
	FuncDESFire       = 7
	FuncGirogo        = 8
	FuncItso          = 9
	FuncUltralightC   = 10
)

var msgNames = map[byte]string{
	MsgVersion: "Version", MsgVersionReply: "VersionReply", MsgStatus: "Status",
	MsgStatusReply: "StatusReply", MsgHeartbeat: "Heartbeat", MsgStartup: "Startup",
	MsgLED: "LED", MsgBuzzer: "Buzzer", MsgCardRelease: "CardRelease", MsgAbortCard: "AbortCard",
	MsgISORead: "ISORead", MsgISOCardRelease: "ISOCardRelease", MsgAPDUProx: "APDUProx",
	MsgAPDUProxReply: "APDUProxReply", MsgDESFireRead: "DESFireRead", MsgDESFireRemoved: "DESFireRemoved",
	MsgDESFireCmd: "DESFireCmd", MsgDESFireCmdReply: "DESFireCmdReply", MsgUnhandledCard: "UnhandledCard",
	MsgCardConfig: "CardConfig", MsgUltralightCmd: "UltralightCmd", MsgUltralightReply: "UltralightReply",
	MsgProxCardFunc: "ProxCardFunc", MsgProxCardFuncResp: "ProxCardFuncReply", MsgLog: "Log",
}

// MsgName returns a readable name for a message type.
func MsgName(t byte) string {
	if n, ok := msgNames[t]; ok {
		return n
	}
	return fmt.Sprintf("0x%02X", t)
}

// Frame is one decoded IPP message.
type Frame struct {
	Seq     byte
	ReplyTo byte
	Type    byte
	Payload []byte
}

func (f Frame) String() string {
	return fmt.Sprintf("%s seq=%02x reply=%02x len=%d %s", MsgName(f.Type), f.Seq, f.ReplyTo, len(f.Payload), hex.EncodeToString(f.Payload))
}

// CRC8Maxim computes CRC-8/MAXIM (poly 0x31 reflected, init 0, no xorout).
func CRC8Maxim(data []byte) byte {
	var crc byte
	for _, b := range data {
		crc ^= b
		for i := 0; i < 8; i++ {
			if crc&1 != 0 {
				crc = (crc >> 1) ^ 0x8C
			} else {
				crc >>= 1
			}
		}
	}
	return crc
}

// CRC32Jam computes CRC-32/JAMCRC (IEEE without the final inversion).
func CRC32Jam(data []byte) uint32 {
	return crc32.ChecksumIEEE(data) ^ 0xFFFFFFFF
}

func hasTrailer(t byte) bool { return t >= 0x80 }

// Encode serialises a frame.
func Encode(f Frame) []byte {
	n := headerLen + len(f.Payload)
	if hasTrailer(f.Type) {
		n += 4
	}
	buf := make([]byte, 0, n)
	buf = append(buf, Sync, f.Seq, f.ReplyTo, f.Type, byte(len(f.Payload)>>8), byte(len(f.Payload)))
	buf = append(buf, CRC8Maxim(buf[:6]))
	buf = append(buf, f.Payload...)
	if hasTrailer(f.Type) {
		buf = binary.LittleEndian.AppendUint32(buf, CRC32Jam(f.Payload))
	}
	return buf
}

// Decoder accumulates bytes from the serial line and extracts frames,
// resynchronising on 0xBC after corruption.
type Decoder struct {
	buf []byte
	// Dropped counts bytes discarded while resyncing.
	Dropped int
}

// Write appends received bytes.
func (d *Decoder) Write(p []byte) { d.buf = append(d.buf, p...) }

// Next returns the next complete frame, or ok=false if more data is needed.
func (d *Decoder) Next() (f Frame, ok bool) {
	for {
		// Skip to sync byte.
		i := 0
		for i < len(d.buf) && d.buf[i] != Sync {
			i++
		}
		if i > 0 {
			d.Dropped += i
			d.buf = d.buf[i:]
		}
		if len(d.buf) < headerLen {
			return Frame{}, false
		}
		if CRC8Maxim(d.buf[:6]) != d.buf[6] {
			d.drop1()
			continue
		}
		t := d.buf[3]
		l := int(binary.BigEndian.Uint16(d.buf[4:6]))
		if l > maxPayload {
			// a stray 0xBC whose CRC-8 matched by chance: without this the
			// decoder would wait for up to 64 KB before the CRC-32 failed
			d.drop1()
			continue
		}
		total := headerLen + l
		if hasTrailer(t) {
			total += 4
		}
		if len(d.buf) < total {
			return Frame{}, false
		}
		payload := d.buf[headerLen : headerLen+l]
		if hasTrailer(t) && binary.LittleEndian.Uint32(d.buf[headerLen+l:total]) != CRC32Jam(payload) {
			d.drop1()
			continue
		}
		f = Frame{Seq: d.buf[1], ReplyTo: d.buf[2], Type: t, Payload: append([]byte(nil), payload...)}
		d.buf = d.buf[total:]
		return f, true
	}
}

// maxPayload is the longest payload the decoder accepts. The longest the
// reader has been seen to send is 105 bytes (its log messages); an APDU
// reply is at most 256 bytes of data plus status.
const maxPayload = 1024

func (d *Decoder) drop1() {
	d.Dropped++
	d.buf = d.buf[1:]
}
