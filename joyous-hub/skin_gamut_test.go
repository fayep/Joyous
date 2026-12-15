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

func labHue(lab [3]float64) float64 {
	return math.Mod(math.Atan2(lab[2], lab[1])*180/math.Pi+360, 360)
}

func everywhere(int, int) float64 { return 1 }

// A pale pink cheek just under the lounge's white ink: the usual map keeps it
// light and turns it yellow. In a face the skin map keeps its hue, leaves it
// visibly tinted, and keeps it within 6 L* of the usual map's lightness
// (darker went brown: Mum Casual).
func TestSkinGamutKeepsPaleSkinPink(t *testing.T) {
	// The lounge's measured inks (colour override, Nov 2026).
	pal := [][3]float64{{30, 33, 50}, {151, 165, 163}, {166, 156, 26}, {108, 34, 27}, {0, 84, 132}, {52, 97, 87}}
	cheek := [3]float64{60, 25 * math.Cos(61*math.Pi/180), 25 * math.Sin(61*math.Pi/180)}
	plain := applyGamutMap(uniformLab(cheek, 4), pal).(*labImage).lab[0]
	skin := applyGamutMapPeople(uniformLab(cheek, 4), pal, everywhere).(*labImage).lab[0]
	if h := labHue(skin); math.Abs(h-61) > 12 {
		t.Fatalf("skin map moved a 61° cheek to %.0f° (usual map: %.0f°)", h, labHue(plain))
	}
	if c := math.Hypot(skin[1], skin[2]); c < 3 {
		t.Fatalf("skin map greyed the cheek: C* %.1f", c)
	}
	if d := plain[0] - skin[0]; d > 6 {
		t.Fatalf("skin map darkened the cheek %.1f L* below the usual map (%.1f -> %.1f)", d, plain[0], skin[0])
	}
}

// Without faces, and for neutrals inside one (teeth, the whites of the eyes),
// the people map is the usual map.
func TestSkinGamutOnlyWarmColoursInFaces(t *testing.T) {
	pal := PaletteSamsungDisplay[:]
	cheek := [3]float64{60, 12, 22}
	if a, b := applyGamutMap(uniformLab(cheek, 4), pal).(*labImage).lab[0], applyGamutMapPeople(uniformLab(cheek, 4), pal, nil).(*labImage).lab[0]; a != b {
		t.Fatalf("no faces: %v != %v", b, a)
	}
	teeth := [3]float64{80, 0.5, 1}
	if a, b := applyGamutMap(uniformLab(teeth, 4), pal).(*labImage).lab[0], applyGamutMapPeople(uniformLab(teeth, 4), pal, everywhere).(*labImage).lab[0]; a != b {
		t.Fatalf("near-white in a face: %v != %v", b, a)
	}
}
