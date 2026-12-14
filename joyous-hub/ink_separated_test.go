package main

import (
	"image"
	"image/color"
	"testing"
)

// An image drawn only in the panel's ink colours comes out dot for dot; one
// stray colour sends it through the normal dither.
func TestInkSeparatedPassesThrough(t *testing.T) {
	pal := [][3]float64{{30, 33, 50}, {151, 165, 163}, {166, 156, 26}, {108, 34, 27}, {0, 84, 132}, {52, 97, 87}}
	img := image.NewRGBA(image.Rect(0, 0, 64, 48))
	for y := range 48 {
		for x := range 64 {
			c := pal[(x*7+y*3)%len(pal)]
			img.SetRGBA(x, y, color.RGBA{uint8(c[0]), uint8(c[1]), uint8(c[2]), 255})
		}
	}
	pipe := standardColorPipeline()
	idx := StuckiTwoPalette(img, pal, pipe, false, stuckiOptionsSamsung(pipe))
	for y := range 48 {
		for x := range 64 {
			if want := (x*7 + y*3) % len(pal); int(idx[y][x]) != want {
				t.Fatalf("(%d,%d): ink %d, want %d", x, y, idx[y][x], want)
			}
		}
	}
	img.SetRGBA(5, 5, color.RGBA{200, 10, 200, 255})
	if _, ok := inkSeparated(img, pal); ok {
		t.Fatal("an image with a non-ink colour counted as ink-separated")
	}
}
