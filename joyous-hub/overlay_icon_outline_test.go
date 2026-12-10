package main

import (
	"image"
	"image/color"
	"testing"
)

// The bordered rain icon gets a black ring like bordered text: every scan
// outward from a solid-white icon pixel crosses at least the text outline's
// width of pixels, at least one solid black, before reaching the background.
func TestBorderedRainIconOutline(t *testing.T) {
	bg := color.RGBA{40, 160, 40, 255}
	for _, fontPx := range []int{40, 64} {
		step := overlayTextOutlineStep(float64(fontPx))
		width := overlayIconSize(fontPx)
		dst := image.NewRGBA(image.Rect(0, 0, width+20, overlayRainIconHeight(width)+20))
		for i := 0; i < len(dst.Pix); i += 4 {
			dst.Pix[i], dst.Pix[i+1], dst.Pix[i+2], dst.Pix[i+3] = bg.R, bg.G, bg.B, 255
		}
		drawBorderedRainIcon(dst, 10, 10, width, fontPx)
		checkOutlineRing(t, dst, bg, step, fontPx)
	}
}

// Bordered text gets the same 2px ring at every size, small lines and the
// caption included, not just the large date.
func TestBorderedTextOutline(t *testing.T) {
	if overlayFontErr != nil {
		t.Skip(overlayFontErr)
	}
	bg := color.RGBA{40, 160, 40, 255}
	for _, size := range []float64{22, 36, 64} {
		face := overlayFace(size)
		w := fontMeasureString(face, "Rain 40%; Dec 09") + 40
		dst := image.NewRGBA(image.Rect(0, 0, w, int(size)*2+20))
		for i := 0; i < len(dst.Pix); i += 4 {
			dst.Pix[i], dst.Pix[i+1], dst.Pix[i+2], dst.Pix[i+3] = bg.R, bg.G, bg.B, 255
		}
		drawBorderedOverlayText(dst, "Rain 40%; Dec 09", 20, 10, face, size)
		if step := overlayTextOutlineStep(size); step != 2 {
			t.Fatalf("size %v: outline step %d, want 2 like the date", size, step)
		}
		checkOutlineRing(t, dst, bg, 2, int(size))
	}
}

// checkOutlineRing: every scan outward from a solid-white pixel crosses at
// least step pixels, one of them solid black, before reaching bg.
func checkOutlineRing(t *testing.T, dst *image.RGBA, bg color.RGBA, step, size int) {
	t.Helper()
	white := func(c color.RGBA) bool { return c.R > 240 && c.G > 240 && c.B > 240 }
	dark := func(c color.RGBA) bool { return c.R < 64 && c.G < 64 && c.B < 64 }
	b := dst.Bounds()
	checked := 0
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			if !white(dst.RGBAAt(x, y)) {
				continue
			}
			for _, d := range [][2]int{{1, 0}, {-1, 0}, {0, 1}, {0, -1}} {
				px, py, ring, black := x+d[0], y+d[1], 0, 0
				for image.Pt(px, py).In(b) && !white(dst.RGBAAt(px, py)) {
					c := dst.RGBAAt(px, py)
					if c == bg {
						if ring < step || black == 0 {
							t.Fatalf("size %d: white at %d,%d meets the background after %d px (%d black), want >= %d with one black", size, x, y, ring, black, step)
						}
						break
					}
					ring++
					if dark(c) {
						black++
					}
					px, py = px+d[0], py+d[1]
				}
				checked++
			}
		}
	}
	if checked == 0 {
		t.Fatalf("size %d: no white pixels drawn", size)
	}
}
