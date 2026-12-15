package main

import (
	"image"
	"image/color"
	"math"
	"testing"
)

func swapTestDither(img image.Image, pal [][3]float64) [][]byte {
	return StuckiDither(img, pal, stuckiOptions{PerceptualInk: true})
}

func inkCounts(idx [][]byte) map[byte]int {
	n := map[byte]int{}
	for _, r := range idx {
		for _, v := range r {
			n[v]++
		}
	}
	return n
}

// viewedError is how far the panel is from the photo as the eye sees it:
// the summed square of their linear-light difference after the blur the
// swaps judge by.
func viewedError(idx [][]byte, pal [][3]float64, img image.Image) float64 {
	h, w := len(idx), len(idx[0])
	L, _ := lightnessPlane(img, w, h)
	d := make([]float32, w*h)
	for y := range h {
		for x := range w {
			d[y*w+x] = float32(lstarToY(srgbToLAB(unitRGB(pal[idx[y][x]]))[0]) - lstarToY(float64(L[y*w+x])))
		}
	}
	e := 0.0
	for _, v := range gaussianBlurPlane(d, w, h, detailSwapView) {
		e += float64(v) * float64(v)
	}
	return e
}

func copyIdx(idx [][]byte) [][]byte {
	out := make([][]byte, len(idx))
	for y := range idx {
		out[y] = append([]byte(nil), idx[y]...)
	}
	return out
}

// Detail the dither drew too weakly: the swaps move dots for it, keep every
// ink's count, and bring the panel closer to the photo as the eye sees it.
func TestDetailSwapBringsDetailCloser(t *testing.T) {
	const w, h = 64, 64
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			v := uint8(150)
			if x%8 == 3 || y%8 == 5 {
				v = 110
			}
			img.SetRGBA(x, y, color.RGBA{v, v, v, 255})
		}
	}
	pal := PaletteSamsungDisplay[:]
	before := swapTestDither(img, pal)
	after := copyIdx(before)
	swapForDetail(after, pal, img, img)

	cb, ca := inkCounts(before), inkCounts(after)
	for k, v := range cb {
		if ca[k] != v {
			t.Fatalf("ink %d count %d -> %d: swaps must keep the inks", k, v, ca[k])
		}
	}
	moved := 0
	for y := range h {
		for x := range w {
			if before[y][x] != after[y][x] {
				moved++
			}
		}
	}
	eb, ea := viewedError(before, pal, img), viewedError(after, pal, img)
	if moved == 0 || ea > 0.9*eb {
		t.Fatalf("%d dots moved, viewed error %.3f -> %.3f: want it at least 10%% lower", moved, eb, ea)
	}
}

// Faint ripples (about 1.5 L*) under noise, like water: drawing them with
// whole dots overshoots, and the swaps used to line the light dots up into
// dashes along them (Instow Quay, Cheddar Caves). Swaps must not take the
// panel further from the photo.
func TestDetailSwapLeavesFaintTextureAlone(t *testing.T) {
	const w, h = 128, 96
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			ripple := 3 * math.Sin(2*math.Pi*float64(y)/5+float64(x)/40)
			noise := float64((x*7919+y*104729)%7) - 3
			v := uint8(math.Round(120 + ripple + noise))
			img.SetRGBA(x, y, color.RGBA{v / 2, v, v + 60, 255})
		}
	}
	pal := PaletteSamsungDisplay[:]
	before := swapTestDither(img, pal)
	after := copyIdx(before)
	swapForDetail(after, pal, img, img)
	if eb, ea := viewedError(before, pal, img), viewedError(after, pal, img); ea > eb {
		t.Fatalf("viewed error %.3f -> %.3f: swaps took the panel further from the photo", eb, ea)
	}
}

// Smooth areas have no detail to follow: a gradient's dots are untouched.
func TestDetailSwapLeavesGradientsAlone(t *testing.T) {
	const w, h = 96, 32
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			img.SetRGBA(x, y, color.RGBA{uint8(40 + x), uint8(90 + x/2), uint8(160 - x/3), 255})
		}
	}
	pal := PaletteSamsungDisplay[:]
	idx := swapTestDither(img, pal)
	orig := copyIdx(idx)
	swapForDetail(idx, pal, img, img)
	for y := range idx {
		for x := range idx[y] {
			if idx[y][x] != orig[y][x] {
				t.Fatalf("dot (%d,%d) moved in a smooth gradient", x, y)
			}
		}
	}
}
