package main

import (
	"image"
	"image/color"
	"log"
	"os"

	"github.com/mileswwatkins/pm3tap/internal/display"
	"github.com/mileswwatkins/pm3tap/internal/rules"
)

var (
	white = color.RGBA{255, 255, 255, 255}
	grey  = color.RGBA{160, 160, 160, 255}
)

// agencyScreen draws the agency's payment-accepted screen on its background
// colour, falling back to its name in large text when there is none.
func agencyScreen(cfg *rules.Config, a *rules.Agency) *image.RGBA {
	bg := display.ParseColor(a.BgColor)
	img := display.NewCanvas(bg)
	if path := cfg.ScreenPath(a); fileExists(path) {
		screen, err := display.LoadImage(path)
		if err == nil {
			box := image.Rect(40, 30, display.Width-40, display.Height-30)
			// An image with the panel's own 5:3 shape is a full-bleed
			// screen (e.g. a gradient that must reach the edges).
			if b := screen.Bounds(); b.Dx()*display.Height == b.Dy()*display.Width {
				box = image.Rect(0, 0, display.Width, display.Height)
			}
			display.DrawFit(img, screen, box)
			return img
		}
		log.Printf("%s: %v", a.ID, err)
	}
	fg := color.RGBA{255, 255, 255, 255}
	if int(bg.R)*299+int(bg.G)*587+int(bg.B)*114 > 128000 {
		fg = color.RGBA{0, 0, 0, 255}
	}
	display.DrawText(img, a.Name, 160, 6, fg)
	display.DrawText(img, "PAYMENT ACCEPTED", 320, 3, fg)
	return img
}

func fileExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

// idleScreen draws agency a's "awaiting tap" screen, or, when a is nil or its
// image won't load, the configured idle_image or "TAP CARD".
func idleScreen(cfg *rules.Config, a *rules.Agency) *image.RGBA {
	img := display.NewCanvas(color.Black)
	full := image.Rect(0, 0, display.Width, display.Height)
	if a != nil {
		idle, err := display.LoadImage(cfg.IdlePath(a))
		if err == nil {
			display.DrawFit(img, idle, full)
			return img
		}
		log.Printf("%s idle screen: %v", a.ID, err)
	}
	if cfg.IdleImage != "" {
		idle, err := display.LoadImage(cfg.Asset(cfg.IdleImage))
		if err == nil {
			display.DrawFit(img, idle, full)
			return img
		}
		log.Printf("idle image: %v", err)
	}
	display.DrawText(img, "TAP CARD", 170, 8, white)
	return img
}

func unknownScreen(uid, family string) *image.RGBA {
	img := display.NewCanvas(color.RGBA{0x70, 0x10, 0x10, 0xFF})
	display.DrawText(img, "UNKNOWN CARD", 140, 6, white)
	display.DrawText(img, family, 270, 3, grey)
	display.DrawText(img, uid, 330, 3, grey)
	return img
}

func messageScreen(lines ...string) *image.RGBA {
	img := display.NewCanvas(color.RGBA{0x10, 0x20, 0x50, 0xFF})
	y := 120
	for i, l := range lines {
		scale := 3
		if i == 0 {
			scale = 5
		}
		display.DrawText(img, l, y, scale, white)
		y += 13*scale + 30
	}
	return img
}
