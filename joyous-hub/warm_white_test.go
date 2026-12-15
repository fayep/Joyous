package main

import (
	"image"
	"math"
	"testing"
)

func uniformLab(lab [3]float64, n int) *labImage {
	li := &labImage{rect: image.Rect(0, 0, n, n), lab: make([][3]float64, n*n), photo: true}
	for i := range li.lab {
		li.lab[i] = lab
	}
	return li
}

// A cream interior has no real whites; 2% near-neutral white paint does.
func TestHasRealWhites(t *testing.T) {
	interior := uniformLab([3]float64{70, 5, 20}, 20)
	if hasRealWhites(interior) {
		t.Fatal("a cream interior counted as having real whites")
	}
	for i := range 8 {
		interior.lab[i] = [3]float64{92, 0.5, 2}
	}
	if !hasRealWhites(interior) {
		t.Fatal("2% near-neutral white at L*92 not counted as real whites")
	}
}

// A tungsten interior: the brightest surfaces (a yellowish highlight, C* 28)
// are its white. Adaptation takes most of the yellow out of them, moves skin
// away from yellow, and keeps lightness.
func TestWarmWhiteAdaptsToTheRoomsLight(t *testing.T) {
	highlight := [3]float64{95, 2, 28}
	skin := [3]float64{60, 13, 21} // 58°
	li := uniformLab(skin, 20)
	for i := range 20 {
		li.lab[i] = highlight
	}
	g, ok := warmWhiteGains(li, warmWhiteStrength)
	if !ok {
		t.Fatal("a warm white was not adapted to")
	}
	out := applyWhiteBalance(li, g)
	h, s := out.lab[0], out.lab[len(out.lab)-1]
	if c := math.Hypot(h[1], h[2]); c > 15 {
		t.Fatalf("highlight still C* %.1f after adaptation (was 28)", c)
	}
	if math.Abs(h[0]-highlight[0]) > 3 || math.Abs(s[0]-skin[0]) > 3 {
		t.Fatalf("lightness moved: highlight %.1f -> %.1f, skin %.1f -> %.1f", highlight[0], h[0], skin[0], s[0])
	}
	if hue := math.Atan2(s[2], s[1]) * 180 / math.Pi; hue > 58 {
		t.Fatalf("skin moved towards yellow: %.0f°", hue)
	}
}

// A cool or neutral brightest patch is left alone (auto white balance owns
// cool casts).
func TestWarmWhiteLeavesCoolLight(t *testing.T) {
	if _, ok := warmWhiteGains(uniformLab([3]float64{90, 0, -6}, 10), warmWhiteStrength); ok {
		t.Fatal("adapted to a cool white")
	}
}
