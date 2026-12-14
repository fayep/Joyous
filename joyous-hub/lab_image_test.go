package main

import (
	"image"
	"image/color"
	"math"
	"testing"
)

func labTestRGBA(r image.Rectangle, alpha bool) *image.RGBA {
	img := image.NewRGBA(r)
	for y := r.Min.Y; y < r.Max.Y; y++ {
		for x := r.Min.X; x < r.Max.X; x++ {
			a := uint8(255)
			if alpha && (x+y)%5 == 0 {
				a = uint8(40 + (x*7)%200)
			}
			img.SetRGBA(x, y, color.RGBA{uint8(x * 37), uint8(y * 53), uint8(x*y + 11), a})
		}
	}
	return img
}

// sRGB -> labImage -> sRGB returns the original bytes, alpha included, for an
// image whose bounds don't start at the origin.
func TestLabImageRoundTrip(t *testing.T) {
	for _, alpha := range []bool{false, true} {
		src := labTestRGBA(image.Rect(3, 5, 40, 29), alpha)
		li := toLabImage(src)
		if (li.alpha != nil) != alpha {
			t.Fatalf("alpha=%v: alpha plane present=%v", alpha, li.alpha != nil)
		}
		if li.Bounds() != src.Bounds() {
			t.Fatalf("bounds %v, want %v", li.Bounds(), src.Bounds())
		}
		back := asRGBA(li)
		for y := src.Rect.Min.Y; y < src.Rect.Max.Y; y++ {
			for x := src.Rect.Min.X; x < src.Rect.Max.X; x++ {
				if got, want := back.RGBAAt(x, y), src.RGBAAt(x, y); got != want {
					t.Fatalf("alpha=%v (%d,%d): %v, want %v", alpha, x, y, got, want)
				}
				if got := li.At(x, y).(color.RGBA); got != src.RGBAAt(x, y) {
					t.Fatalf("At(%d,%d) = %v, want %v", x, y, got, src.RGBAAt(x, y))
				}
			}
		}
	}
}

// labMap on a labImage and labMapImage on the same RGBA agree at 8 bits, and
// the labImage shortcuts (newLabGrid, labRowsParallel, moreColorsThan) see
// the same LAB values a conversion would.
func TestLabImageMatchesRGBAPath(t *testing.T) {
	src := labTestRGBA(image.Rect(0, 0, 31, 17), false)
	li := toLabImage(src)
	fn := func(_, _ int, lab *[3]float64) bool { lab[0] = lab[0]*0.9 + 5; lab[1] *= 1.1; return true }
	a := asRGBA(labMap(li, fn))
	bImg := labMapImage(src, fn)
	for y := range 17 {
		for x := range 31 {
			if a.RGBAAt(x, y) != bImg.RGBAAt(x, y) {
				t.Fatalf("(%d,%d): labImage %v, RGBA %v", x, y, a.RGBAAt(x, y), bImg.RGBAAt(x, y))
			}
		}
	}
	g, want := newLabGrid(li), newLabGrid(src)
	for i := range want.lab {
		if g.lab[i] != want.lab[i] {
			t.Fatalf("grid %d: %v, want %v", i, g.lab[i], want.lab[i])
		}
	}
	labRowsParallel(li, func(y int, lab [][3]float64) {
		for x := range lab {
			if lab[x] != want.lab[y*31+x] {
				t.Errorf("row %d px %d differs", y, x)
			}
		}
	})
	if !moreColorsThan(li, 6) {
		t.Fatal("photo labImage reported as 6 colours or fewer")
	}
}

// The gamut map keeps a labImage a labImage and brings an out-of-reach
// bright yellow into the inks' reach.
func TestGamutMapOnLabImage(t *testing.T) {
	pal := PaletteSamsungDisplay[:]
	white := srgbToLAB(unitRGB(pal[1]))[0]
	img := image.NewRGBA(image.Rect(0, 0, 8, 8))
	rgb := labToSRGB([3]float64{white - 3, -2, 85})
	for i := 0; i < len(img.Pix); i += 4 {
		img.Pix[i], img.Pix[i+1], img.Pix[i+2], img.Pix[i+3] = floatTo8(rgb[0]), floatTo8(rgb[1]), floatTo8(rgb[2]), 255
	}
	img.Pix[0]++ // vary one pixel so the image counts as a photo
	li := toLabImage(img)
	out, ok := applyGamutMap(li, pal).(*labImage)
	if !ok {
		t.Fatal("gamut map on a labImage should return a labImage")
	}
	in, got := li.lab[9], out.lab[9]
	if c0, c1 := math.Hypot(in[1], in[2]), math.Hypot(got[1], got[2]); c1 >= c0 {
		t.Fatalf("chroma %.1f -> %.1f: want it reduced", c0, c1)
	}
	if h := inkHullFor(pal); !h.contains(h.enc(got), gamutMapTol+1) {
		t.Fatalf("mapped %v not reachable", got)
	}
}
