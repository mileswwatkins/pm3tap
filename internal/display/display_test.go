package display

import (
	"image"
	"image/color"
	"testing"
)

func TestToBGRX(t *testing.T) {
	img := NewCanvas(color.RGBA{0x11, 0x22, 0x33, 0xFF})
	img.Set(Width-1, Height-1, color.RGBA{0xAA, 0xBB, 0xCC, 0xFF})
	out := ToBGRX(img)
	if len(out) != 1536000 {
		t.Fatalf("frame size %d", len(out))
	}
	if got := out[:4]; got[0] != 0x33 || got[1] != 0x22 || got[2] != 0x11 || got[3] != 0xFF {
		t.Errorf("first pixel % X", got)
	}
	if got := out[len(out)-4:]; got[0] != 0xCC || got[1] != 0xBB || got[2] != 0xAA {
		t.Errorf("last pixel % X", got)
	}
}

func TestDrawFitKeepsAspect(t *testing.T) {
	dst := NewCanvas(color.Black)
	src := image.NewRGBA(image.Rect(0, 0, 100, 50))
	for i := range src.Pix {
		src.Pix[i] = 0xFF
	}
	DrawFit(dst, src, image.Rect(0, 0, Width, Height))
	// 100x50 into 800x480 => 800x400, letterboxed 40px top and bottom.
	if c := dst.RGBAAt(400, 20); c.R != 0 {
		t.Errorf("letterbox not black: %v", c)
	}
	if c := dst.RGBAAt(400, 240); c.R != 0xFF {
		t.Errorf("centre not white: %v", c)
	}
}

func TestParseColor(t *testing.T) {
	if c := ParseColor("#0080ff"); c != (color.RGBA{0, 0x80, 0xFF, 0xFF}) {
		t.Errorf("got %v", c)
	}
	if c := ParseColor("bogus"); c != (color.RGBA{0, 0, 0, 0xFF}) {
		t.Errorf("got %v", c)
	}
}
