package main

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"strings"

	"golang.org/x/image/font"
	"golang.org/x/image/font/basicfont"
	"golang.org/x/image/math/fixed"
)

// paletteInkJoy8Send (P1) is the flat sRGB stand-in for each ink of an 8-ink
// InkJoy panel, in paletteInkJoy28Display's index order: the 6 shared
// primaries, then goldenrod and orange. It only draws and snaps calibration
// charts (photos are dithered against the measured display palette), so the
// values just need to be distinct and recognisable.
var paletteInkJoy8Send = [8][3]float64{
	{0, 0, 0},
	{255, 255, 255},
	{255, 255, 0},
	{255, 0, 0},
	{0, 0, 255},
	{0, 255, 0},
	{255, 192, 0}, // pale goldenrod
	{255, 128, 0}, // orange
}

// inkjoyChartSendPalette is the P1 chart palette for a panel with n inks.
func inkjoyChartSendPalette(n int) ([][3]float64, bool) {
	switch n {
	case len(PaletteInkJoySend):
		return PaletteInkJoySend[:], true
	case len(paletteInkJoy8Send):
		return paletteInkJoy8Send[:], true
	}
	return nil, false
}

// inkjoyCalibrationChart draws the primaries chart for dev: one swatch per
// ink in its palette (dev.InkNames), as a 3x2 grid for 6 inks or 4x2 for 8,
// at the panel's size in the orientation the frame hangs, so it reaches the
// glass unscaled and uncropped. The name carries "color-primaries", which
// marks the stored image FlatRGB.
func inkjoyCalibrationChart(dev *Device) (name string, data []byte, err error) {
	names := dev.InkNames()
	pal, ok := inkjoyChartSendPalette(len(names))
	if !ok {
		return "", nil, fmt.Errorf("no calibration chart for a %d-ink panel", len(names))
	}
	w, h := inkjoyChartSize(dev)
	data, err = primariesChartPNG("InkJoy", names, pal, w, h)
	return fmt.Sprintf("color-primaries-%dink-%dx%d.png", len(names), w, h), data, err
}

// primariesChartPNG encodes primariesChartImage as a PNG.
func primariesChartPNG(title string, names []string, pal [][3]float64, w, h int) ([]byte, error) {
	var buf bytes.Buffer
	if err := png.Encode(&buf, primariesChartImage(title, names, pal, w, h)); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// inkjoyChartSize is the panel's native size in the frame's hanging
// orientation. The 28.5" encoder takes portrait as 2160x3060 and rotates a
// landscape (3060x2160) image onto the panel itself. The 10" path rotates a
// portrait image onto its 1600x1200 wire shape without cropping, so a
// portrait-hung 10" needs a 1200x1600 chart.
func inkjoyChartSize(dev *Device) (w, h int) {
	if dev.TransitionKind() == TransitionKindInkJoy28 {
		if dev.Portrait {
			return ij28W, ij28H
		}
		return ij28H, ij28W
	}
	if dev.Portrait {
		return frameH, frameW
	}
	return frameW, frameH
}

// primariesChartImage draws a primaries calibration chart (InkJoy or Samsung): a title bar, then a
// two-deep grid of swatches, one per ink (4x2 for 8 inks, 3x2 for 6), with
// the long run of the grid along the image's long side so every swatch stays
// broad. Each swatch carries its name and P1 hex on a dark tab in its top-left
// corner. Every pixel is either an exact palette colour or the near-black/
// near-white label chrome (the bitmap font has no antialiasing), so a flat
// per-pixel snap puts each swatch on exactly one ink.
func primariesChartImage(title string, names []string, pal [][3]float64, w, h int) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.Draw(img, img.Bounds(), image.NewUniform(color.RGBA{0x22, 0x22, 0x22, 255}), image.Point{}, draw.Src)

	scale := max(1, min(w, h)/400) // 7x13 glyphs → 5x on the 28.5", 3x on the 10"
	titleH := 13*scale + 2*scale*4
	draw.Draw(img, image.Rect(0, 0, w, titleH), image.NewUniform(color.RGBA{0x0e, 0x0e, 0x0e, 255}), image.Point{}, draw.Src)
	drawChartText(img, 4*scale, 4*scale, scale, fmt.Sprintf("%s P1 primaries (%d inks), flat RGB for P2 photo", title, len(names)))

	long := (len(names) + 1) / 2
	cols, rows := long, 2
	if h-titleH > w {
		cols, rows = 2, long
	}
	gap := max(2, 2*scale)
	gridH := h - titleH
	tabW := (len("#000000")*7 + 8) * scale
	for _, name := range names {
		tabW = max(tabW, (len(name)*7+8)*scale)
	}
	tabH := 2*16*scale + 4*scale
	for i, name := range names {
		col, row := i%cols, i/cols
		x0, x1 := col*w/cols, (col+1)*w/cols-gap
		y0, y1 := titleH+gap+row*gridH/rows, titleH+(row+1)*gridH/rows-gap
		if col == 0 {
			x0 = gap
		}
		c := pal[i]
		draw.Draw(img, image.Rect(x0, y0, x1, y1),
			image.NewUniform(color.RGBA{uint8(c[0]), uint8(c[1]), uint8(c[2]), 255}), image.Point{}, draw.Src)
		draw.Draw(img, image.Rect(x0, y0, x0+tabW, y0+tabH),
			image.NewUniform(color.RGBA{0x22, 0x22, 0x22, 255}), image.Point{}, draw.Src)
		drawChartText(img, x0+4*scale, y0+4*scale, scale, name)
		drawChartText(img, x0+4*scale, y0+4*scale+16*scale, scale,
			fmt.Sprintf("#%02X%02X%02X", uint8(c[0]), uint8(c[1]), uint8(c[2])))
	}
	return img
}

// drawChartText draws s in the 7x13 bitmap font at an integer scale with its
// top-left at (x, y), nearest-neighbour enlarged so edges stay hard.
func drawChartText(dst *image.RGBA, x, y, scale int, s string) {
	face := basicfont.Face7x13
	small := image.NewAlpha(image.Rect(0, 0, 7*len(s), 13))
	d := &font.Drawer{Dst: small, Src: image.Opaque, Face: face, Dot: fixed.P(0, face.Ascent)}
	d.DrawString(s)
	ink := color.RGBA{0xf0, 0xf0, 0xf0, 255}
	b := dst.Bounds()
	for sy := range 13 {
		for sx := range small.Rect.Dx() {
			if small.AlphaAt(sx, sy).A < 128 {
				continue
			}
			for dy := range scale {
				for dx := range scale {
					px, py := x+sx*scale+dx, y+sy*scale+dy
					if (image.Point{px, py}).In(b) {
						dst.SetRGBA(px, py, ink)
					}
				}
			}
		}
	}
}

// snapToPaletteIndices maps each pixel of img to its nearest palette index.
func snapToPaletteIndices(img image.Image, pal [][3]float64) [][]byte {
	b := img.Bounds()
	out := make([][]byte, b.Dy())
	for y := range b.Dy() {
		out[y] = make([]byte, b.Dx())
		for x := range b.Dx() {
			r, g, bv, _ := img.At(b.Min.X+x, b.Min.Y+y).RGBA()
			out[y][x] = byte(nearestColor([3]float64{float64(r >> 8), float64(g >> 8), float64(bv >> 8)}, pal))
		}
	}
	return out
}

// ensureInkJoyCalibrationChartID stores dev's primaries chart once per name
// (ink count + size) and returns its image ID.
func (s *ImageStore) ensureInkJoyCalibrationChartID(dev *Device) (string, error) {
	name, data, err := inkjoyCalibrationChart(dev)
	if err != nil {
		return "", err
	}
	imgs, err := s.ListImages()
	if err != nil {
		return "", err
	}
	for _, m := range imgs {
		if strings.EqualFold(m.Name, name) {
			return m.ID, nil
		}
	}
	return s.Store(bytes.NewReader(data), name)
}
