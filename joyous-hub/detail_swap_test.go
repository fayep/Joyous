package main

import (
	"image"
	"image/color"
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

// A faint one-pixel line on mid grey, too subtle for the dither to place on
// its own: the swaps move darker dots onto it and keep every ink's count.
func TestDetailSwapMovesDarkDotsOntoLines(t *testing.T) {
	const w, h = 64, 64
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			v := uint8(150)
			if x == 31 {
				v = 132
			}
			img.SetRGBA(x, y, color.RGBA{v, v, v, 255})
		}
	}
	pal := PaletteSamsungDisplay[:]
	before := swapTestDither(img, pal)
	after := swapTestDither(img, pal)
	swapForDetail(after, pal, img, stuckiDetailSwap)

	cb, ca := inkCounts(before), inkCounts(after)
	for k, v := range cb {
		if ca[k] != v {
			t.Fatalf("ink %d count %d -> %d: swaps must keep the inks", k, v, ca[k])
		}
	}
	// Mean lightness of the inks on the line: the swaps make it darker.
	inkL := make([]float64, len(pal))
	for i, c := range pal {
		inkL[i] = srgbToLAB(unitRGB(c))[0]
	}
	lineL := func(idx [][]byte) float64 {
		s := 0.0
		for y := range h {
			s += inkL[idx[y][31]]
		}
		return s / h
	}
	if b, a := lineL(before), lineL(after); a > b-2 {
		t.Fatalf("line's mean ink L* %.1f -> %.1f: want it at least 2 darker", b, a)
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
	orig := make([][]byte, h)
	for y := range idx {
		orig[y] = append([]byte(nil), idx[y]...)
	}
	swapForDetail(idx, pal, img, stuckiDetailSwap)
	for y := range idx {
		for x := range idx[y] {
			if idx[y][x] != orig[y][x] {
				t.Fatalf("dot (%d,%d) moved in a smooth gradient", x, y)
			}
		}
	}
}
