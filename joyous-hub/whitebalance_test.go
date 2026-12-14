package main

import (
	"image"
	"image/color"
	"math"
	"testing"
)

// scene: top 30% sky, then a white patch and a grey/coloured body, all with
// the given cast added in LAB.
func wbScene(castA, castB, whiteL float64) *labImage {
	const w, h = 60, 100
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			lab := [3]float64{50, 20 * math.Cos(float64(x)), 20 * math.Sin(float64(y))} // varied colour
			switch {
			case y < 30:
				lab = [3]float64{75, -5, -30} // sky
			case x < 10:
				lab = [3]float64{whiteL, 0, 0} // white paint
			}
			lab[1] += castA
			lab[2] += castB
			c := labToSRGB(lab)
			img.SetRGBA(x, y, color.RGBA{uint8(c[0]*255 + .5), uint8(c[1]*255 + .5), uint8(c[2]*255 + .5), 255})
		}
	}
	return toLabImage(img)
}

func TestWhiteBalanceRemovesCoolCast(t *testing.T) {
	li := wbScene(-4, -12, 92)
	g, ok := whiteBalanceGains(li)
	if !ok {
		t.Fatal("cool cast with real whites should be corrected")
	}
	out := applyWhiteBalance(li, g)
	before, after := li.lab[50*60+2], out.lab[50*60+2]
	if math.Hypot(after[1], after[2]) > 0.5*math.Hypot(before[1], before[2]) {
		t.Fatalf("white paint still cast: before %.1f after %.1f", before, after)
	}
	if math.Abs(after[0]-before[0]) > 1.5 {
		t.Fatalf("lightness moved: %.1f -> %.1f", before[0], after[0])
	}
}

func TestWhiteBalanceLeavesWarmCastAndDarkPhotos(t *testing.T) {
	if _, ok := whiteBalanceGains(wbScene(2, 12, 92)); ok {
		t.Fatal("warm cast (sunset, tungsten) must be left alone")
	}
	if _, ok := whiteBalanceGains(wbScene(-4, -12, 60)); ok {
		t.Fatal("no real whites: must be left alone")
	}
}

func TestLinearRGBRoundTrip(t *testing.T) {
	for _, lab := range [][3]float64{{50, 10, -20}, {90, -3, 5}, {20, 30, 30}} {
		got := linearRGBToLab(labToLinearRGB(lab))
		for k := range 3 {
			if math.Abs(got[k]-lab[k]) > 1e-4 { // the matrices are 4-5 digit constants
				t.Fatalf("%v -> %v", lab, got)
			}
		}
	}
}
