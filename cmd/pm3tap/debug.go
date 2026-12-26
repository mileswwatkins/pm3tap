package main

import (
	"fmt"
	"image"
	"image/color"
	"net"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/mileswwatkins/pm3tap/internal/display"
)

// debugHold is how long an ISO card must rest on the reader to open the debug
// screen. The screen stays up until a different card is tapped.
const debugHold = 10 * time.Second

// debugScreen shows the PM3's addresses, how long it has been up and when
// pm3tap was last deployed.
func debugScreen(now time.Time) *image.RGBA {
	img := display.NewCanvas(color.RGBA{0x10, 0x10, 0x10, 0xFF})
	green := color.RGBA{0x40, 0xF0, 0x60, 0xFF}
	grey := color.RGBA{0xA0, 0xA0, 0xA0, 0xFF}

	lines := []string{"IP " + strings.Join(ipAddrs(), ", ")}
	var zone string
	if up, err := systemUptime(); err == nil {
		lines = append(lines, "UPTIME "+formatUptime(up))
	} else {
		lines = append(lines, "UPTIME ?")
	}
	if t, err := deployedAt(); err == nil {
		lines = append(lines, "DEPLOYED "+t.Format("2006-01-02 15:04 MST"))
		zone = zoneName(t)
	} else {
		lines = append(lines, "DEPLOYED ?")
	}

	display.DrawText(img, "DEBUG", 40, 4, green)
	y := 130
	for _, l := range lines {
		display.DrawText(img, l, y, 3, color.White)
		y += 39 + 30
	}
	if zone != "" {
		// under the deploy time
		display.DrawText(img, zone, y-22, 2, grey)
	}
	display.DrawText(img, "TAP ANOTHER CARD TO EXIT", 400, 2, grey)
	display.DrawText(img, now.Format("15:04"), 440, 2, grey)
	return img
}

// ipAddrs lists the IPv4 addresses of the interfaces that are up, other
// than loopback.
func ipAddrs() []string {
	var out []string
	ifs, _ := net.Interfaces()
	for _, i := range ifs {
		if i.Flags&net.FlagUp == 0 || i.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, _ := i.Addrs()
		for _, a := range addrs {
			if n, ok := a.(*net.IPNet); ok && n.IP.To4() != nil {
				out = append(out, n.IP.String())
			}
		}
	}
	if len(out) == 0 {
		return []string{"none"}
	}
	return out
}

// systemUptime reads how long the PM3 has been running from /proc/uptime.
func systemUptime() (time.Duration, error) {
	b, err := os.ReadFile("/proc/uptime")
	if err != nil {
		return 0, err
	}
	f := strings.Fields(string(b))
	if len(f) == 0 {
		return 0, fmt.Errorf("empty /proc/uptime")
	}
	s, err := strconv.ParseFloat(f[0], 64)
	if err != nil {
		return 0, err
	}
	return time.Duration(s * float64(time.Second)), nil
}

// formatUptime gives e.g. "4D 02:17" or "02:17" (hours:minutes).
func formatUptime(d time.Duration) string {
	mins := int(d / time.Minute)
	days, hours, m := mins/(24*60), mins/60%24, mins%60
	if days > 0 {
		return fmt.Sprintf("%dD %02d:%02d", days, hours, m)
	}
	return fmt.Sprintf("%02d:%02d", hours, m)
}

// deployedAt is when pm3tap was last deployed: make deploy copies a fresh
// binary every time, and scp gives the copy the current time.
func deployedAt() (time.Time, error) {
	exe, err := os.Executable()
	if err != nil {
		return time.Time{}, err
	}
	st, err := os.Stat(exe)
	if err != nil {
		return time.Time{}, err
	}
	return st.ModTime(), nil
}

// zoneNames spells out the US abbreviations; other zones show their IANA name.
var zoneNames = map[string]string{
	"EST": "Eastern Standard Time", "EDT": "Eastern Daylight Time",
	"CST": "Central Standard Time", "CDT": "Central Daylight Time",
	"MST": "Mountain Standard Time", "MDT": "Mountain Daylight Time",
	"PST": "Pacific Standard Time", "PDT": "Pacific Daylight Time",
	"AKST": "Alaska Standard Time", "AKDT": "Alaska Daylight Time",
	"HST": "Hawaii Standard Time", "UTC": "Coordinated Universal Time",
}

// zoneName is a readable name for t's time zone, e.g. "Central Standard Time
// (US/Central)": the spelled-out abbreviation plus the system's IANA zone
// (from $TZ or the /etc/localtime link), whichever are known.
func zoneName(t time.Time) string {
	abbr, _ := t.Zone()
	iana := os.Getenv("TZ")
	if iana == "" {
		if l, err := os.Readlink("/etc/localtime"); err == nil {
			if _, after, ok := strings.Cut(l, "zoneinfo/"); ok {
				iana = after
			}
		}
	}
	switch full := zoneNames[abbr]; {
	case full != "" && iana != "":
		return full + " (" + iana + ")"
	case full != "":
		return full
	case iana != "":
		return iana
	}
	return ""
}
