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
	if got := nearestColorThresholdModPeach(lips, lips, 0, pal, paletteLab(pal), nil, 0, 0, 0); got != red {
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

// Skin with a violet cast (Dad in Mum & Dad @ Winery) is LAB-nearest the
// lounge's dark blue ink, but must not be drawn with it: a third of his face
// became blue dots. Blue is not among the three RGB-nearest inks for these.
func TestPerceptualInkKeepsDarkBlueOutOfSkin(t *testing.T) {
	lounge := [][3]float64{{30, 33, 50}, {151, 165, 163}, {166, 156, 26}, {108, 34, 27}, {0, 84, 132}, {52, 97, 87}}
	const blue = 4
	labC := paletteLab(lounge)
	for _, skin := range [][3]float64{{110, 90, 115}, {115, 90, 120}, {110, 95, 115}} {
		l := pickLab(skin)
		nearest, nd := -1, math.Inf(1)
		for i, q := range labC {
			if d := sq3(l, q); d < nd {
				nearest, nd = i, d
			}
		}
		if nearest != blue {
			t.Fatalf("premise: %v should be LAB-nearest the blue ink, got %d", skin, nearest)
		}
		if got := nearestColorThresholdModPeach(skin, skin, 0, lounge, labC, nil, 0, 0, 0); got == blue {
			t.Fatalf("violet-tinted skin %v drawn with the dark blue ink", skin)
		}
	}
}
