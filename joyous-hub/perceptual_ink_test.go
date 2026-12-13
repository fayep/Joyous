package main

import (
	"math"
	"testing"
)

// A dusky pink lipstick is nearer the 28.5"'s brown ink than its red in RGB,
// but nearer the red by eye; perceptual choice must pick the red.
func TestPerceptualInkPicksRedForLipstick(t *testing.T) {
	// the 28.5"'s meter-measured inks (its colour override)
	pal := [][3]float64{{26, 39, 64}, {155, 168, 164}, {168, 156, 20}, {113, 28, 20}, {0, 88, 144}, {43, 95, 71}, {152, 154, 105}, {127, 72, 39}}
	lips := [3]float64{114, 52, 68}
	const red, brown = 3, 7
	if got := nearestColor(lips, pal); got != brown {
		t.Fatalf("premise: RGB-nearest ink should be brown (%d), got %d", brown, got)
	}
	if got := nearestColorThresholdModPeach(lips, lips, 0, pal, paletteLab(pal), 0, 0, 0); got != red {
		t.Fatalf("perceptual choice picked ink %d, want red (%d)", got, red)
	}
}

func TestPickLabMatchesExactConversion(t *testing.T) {
	for _, rgb := range [][3]float64{{0, 0, 0}, {255, 255, 255}, {114, 52, 68}, {30, 200, 90}, {300, -20, 128}} {
		c := [3]float64{math.Max(0, math.Min(255, rgb[0])) / 255, math.Max(0, math.Min(255, rgb[1])) / 255, math.Max(0, math.Min(255, rgb[2])) / 255}
		want, got := srgbToLAB(c), pickLab(rgb)
		if d := math.Sqrt(sq3(want, got)); d > 2 {
			t.Fatalf("%v: table LAB %v vs exact %v (ΔE %.2f)", rgb, got, want, d)
		}
	}
}

func sq3(a, b [3]float64) float64 {
	return (a[0]-b[0])*(a[0]-b[0]) + (a[1]-b[1])*(a[1]-b[1]) + (a[2]-b[2])*(a[2]-b[2])
}
