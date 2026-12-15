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

// The lounge's measured inks (colour override, Nov 2026).
var testInksLounge = [][3]float64{{30, 33, 50}, {151, 165, 163}, {166, 156, 26}, {108, 34, 27}, {0, 84, 132}, {52, 97, 87}}

// A pale pink cheek just under the lounge's white ink. The usual map (9x
// lightness) kept it light and turned it yellow (97°). The warm map keeps its
// hue, leaves it visibly tinted, and keeps it within 6 L* of the usual map's
// lightness (darker went brown: Mum Casual).
func TestWarmGamutKeepsPaleSkinPink(t *testing.T) {
	cheek := [3]float64{60, 25 * math.Cos(61*math.Pi/180), 25 * math.Sin(61*math.Pi/180)}
	h := inkHullFor(testInksLounge)
	h.tableOnce.Do(h.buildMapTable)
	plain := h.mapped(cheek)
	got := applyGamutMap(uniformLab(cheek, 4), testInksLounge).(*labImage).lab[0]
	if hue := labHue(got); math.Abs(hue-61) > 12 {
		t.Fatalf("a 61° cheek mapped to %.0f° (usual map: %.0f°)", hue, labHue(plain))
	}
	if c := math.Hypot(got[1], got[2]); c < 3 {
		t.Fatalf("the cheek went grey: C* %.1f", c)
	}
	if d := plain[0] - got[0]; d > 6 {
		t.Fatalf("the cheek went %.1f L* darker than the usual map (%.1f -> %.1f)", d, plain[0], got[0])
	}
}

// Cream (a curtain, a rug) near panel white: its hue moves less than half as
// far as under the usual map, which turned it yellow (78° -> 107°).
func TestWarmGamutKeepsCreamOffYellow(t *testing.T) {
	cream := [3]float64{64, 22 * math.Cos(78*math.Pi/180), 22 * math.Sin(78*math.Pi/180)}
	h := inkHullFor(testInksLounge)
	h.tableOnce.Do(h.buildMapTable)
	plain := labHue(h.mapped(cream))
	got := labHue(applyGamutMap(uniformLab(cream, 4), testInksLounge).(*labImage).lab[0])
	if got-78 > (plain-78)/2 {
		t.Fatalf("cream (78°) mapped to %.0f° (usual map: %.0f°)", got, plain)
	}
}

// Neutrals and cool colours keep the usual map.
func TestWarmGamutLeavesCoolColours(t *testing.T) {
	h := inkHullFor(testInksLounge)
	h.tableOnce.Do(h.buildMapTable)
	for _, lab := range [][3]float64{{80, 0.5, 1}, {60, -30, -40}, {40, 10, -60}} {
		got := applyGamutMap(uniformLab(lab, 4), testInksLounge).(*labImage).lab[0]
		if want := lab; h.contains(h.enc(lab), gamutMapTol) {
			if got != want {
				t.Fatalf("reachable %v changed to %v", lab, got)
			}
			continue
		}
		if want := h.mapped(lab); math.Abs(got[0]-want[0])+math.Abs(got[1]-want[1])+math.Abs(got[2]-want[2]) > 1e-6 {
			t.Fatalf("%v: warm map applied (%v, usual %v)", lab, got, want)
		}
	}
}
