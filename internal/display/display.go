// Package display renders screens and writes them to the PM3's 800x480
// BGRX framebuffer.
package display

import (
	"fmt"
	"image"
	"image/color"
	_ "image/jpeg"
	"image/png"
	"os"
	"strconv"
	"strings"

	"golang.org/x/image/draw"
	"golang.org/x/image/font"
	"golang.org/x/image/font/basicfont"
	"golang.org/x/image/math/fixed"
)

const (
	Width  = 800
	Height = 480
)

// Framebuffer is an open /dev/fb0.
type Framebuffer struct {
	f *os.File
}

// Open opens the framebuffer device and disables screen blanking.
func Open(path string) (*Framebuffer, error) {
	f, err := os.OpenFile(path, os.O_WRONLY, 0)
	if err != nil {
		return nil, err
	}
	name := strings.TrimPrefix(path, "/dev/")
	_ = os.WriteFile("/sys/class/graphics/"+name+"/blank", []byte("0"), 0644)
	return &Framebuffer{f: f}, nil
}

// Show writes a pre-converted frame (see ToBGRX).
func (fb *Framebuffer) Show(frame []byte) error {
	_, err := fb.f.WriteAt(frame, 0)
	return err
}

// Close closes the device.
func (fb *Framebuffer) Close() error { return fb.f.Close() }

// ToBGRX converts an 800x480 image into the framebuffer's byte layout.
func ToBGRX(img *image.RGBA) []byte {
	out := make([]byte, Width*Height*4)
	for y := 0; y < Height; y++ {
		src := img.Pix[y*img.Stride : y*img.Stride+Width*4]
		dst := out[y*Width*4 : (y+1)*Width*4]
		for x := 0; x < Width*4; x += 4 {
			dst[x+0] = src[x+2]
			dst[x+1] = src[x+1]
			dst[x+2] = src[x+0]
			dst[x+3] = 0xFF
		}
	}
	return out
}

// ParseColor parses "#rrggbb" (default black).
func ParseColor(s string) color.RGBA {
	s = strings.TrimPrefix(s, "#")
	v, err := strconv.ParseUint(s, 16, 32)
	if len(s) != 6 || err != nil {
		return color.RGBA{0, 0, 0, 255}
	}
	return color.RGBA{byte(v >> 16), byte(v >> 8), byte(v), 255}
}

// LoadImage decodes a PNG or JPEG file.
func LoadImage(path string) (image.Image, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	img, _, err := image.Decode(f)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return img, nil
}

// NewCanvas returns a screen-sized image filled with bg.
func NewCanvas(bg color.Color) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, Width, Height))
	draw.Draw(img, img.Bounds(), image.NewUniform(bg), image.Point{}, draw.Src)
	return img
}

// DrawFit scales src to fit inside box (keeping aspect ratio), centres it
// there and composites it over dst (PNG transparency is respected).
func DrawFit(dst *image.RGBA, src image.Image, box image.Rectangle) {
	sb := src.Bounds()
	scale := min(float64(box.Dx())/float64(sb.Dx()), float64(box.Dy())/float64(sb.Dy()))
	w, h := int(float64(sb.Dx())*scale), int(float64(sb.Dy())*scale)
	x := box.Min.X + (box.Dx()-w)/2
	y := box.Min.Y + (box.Dy()-h)/2
	draw.CatmullRom.Scale(dst, image.Rect(x, y, x+w, y+h), src, sb, draw.Over, nil)
}

// DrawText draws a line of text centred horizontally with its top at y,
// using a bitmap font enlarged by an integer scale (reduced if the text
// would not fit the screen width).
func DrawText(dst *image.RGBA, text string, y, scale int, col color.Color) {
	face := basicfont.Face7x13
	w := font.MeasureString(face, text).Ceil()
	h := face.Metrics().Height.Ceil()
	for scale > 1 && w*scale > Width-40 {
		scale--
	}
	small := image.NewRGBA(image.Rect(0, 0, w, h))
	d := font.Drawer{Dst: small, Src: image.NewUniform(col), Face: face, Dot: fixed.P(0, face.Metrics().Ascent.Ceil())}
	d.DrawString(text)
	x := (Width - w*scale) / 2
	draw.NearestNeighbor.Scale(dst, image.Rect(x, y, x+w*scale, y+h*scale), small, small.Bounds(), draw.Over, nil)
}

// SavePNG writes an image to disk (used for previews).
func SavePNG(path string, img image.Image) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()
	return png.Encode(f, img)
}
