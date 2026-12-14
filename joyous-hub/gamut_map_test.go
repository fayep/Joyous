package main

import (
	"math"
	"testing"
)

var testInks28 = [][3]float64{{26, 39, 64}, {155, 168, 164}, {168, 156, 20}, {113, 28, 20}, {0, 88, 144}, {43, 95, 71}, {152, 154, 105}, {127, 72, 39}}

// Every ink is inside its own hull; an out-of-reach colour maps onto the hull
// (reachable), keeps roughly its lightness, and in-reach colours are untouched.
func TestGamutMapReachable(t *testing.T) {
	h := inkHullFor(testInks28)
	for _, p := range testInks28 {
		if !h.contains(p, gamutMapTol) {
			t.Fatalf("ink %v outside its own hull", p)
		}
	}
	magenta := [3]float64{55, 70, -40}
	out, ok := h.mapIntoInkHull(magenta)
	if !ok {
		t.Fatal("pure magenta should be out of the 28.5\"'s reach")
	}
	if !h.contains(labTo255(out), gamutMapTol+0.5) {
		t.Fatalf("mapped %v not reachable", out)
	}
	if math.Abs(out[0]-magenta[0]) > gamutMapMaxDL+1 {
		t.Fatalf("lightness moved %.1f -> %.1f, beyond the cap", magenta[0], out[0])
	}
	inReach := srgbToLAB(unitRGB([3]float64{90, 90, 90}))
	if got, ok := h.mapIntoInkHull(inReach); ok || got != inReach {
		t.Fatalf("an in-reach grey was moved: %v -> %v", inReach, got)
	}
}

// A violet blended from red and blue ink is drawn with red and blue (the
// tetrahedron containing it), not substituted by black and white.
func TestInkQuadsUseTheBlendsInks(t *testing.T) {
	q := inkQuadsFor(testInks28)
	const red, blue = 3, 4
	var violet [3]float64
	for k := range 3 {
		violet[k] = 0.45*testInks28[red][k] + 0.45*testInks28[blue][k] + 0.10*testInks28[1][k]
	}
	m := q.maskFor(violet)
	if m&(1<<red) == 0 || m&(1<<blue) == 0 {
		t.Fatalf("violet's ink set %08b lacks red or blue", m)
	}
}

// A pink beyond the panel's reach becomes a red + white pink: reachable, its
// lightness roughly kept, warmer but still pink-red, and with more chroma than
// a grey at its own hue.
func TestGamutMapPinkBecomesRedPlusWhite(t *testing.T) {
	h := inkHullFor(testInks28)
	h.tableOnce.Do(h.buildMapTable)
	pink := [3]float64{48, 49, 2}
	out := h.mapped(pink)
	if !h.contains(labTo255(out), gamutMapTol+1) {
		t.Fatalf("mapped %v not reachable", out)
	}
	hue := math.Atan2(out[2], out[1]) * 180 / math.Pi
	if math.Abs(out[0]-pink[0]) > 5 || hue < 0 || hue > 45 || math.Hypot(out[1], out[2]) < 10 {
		t.Fatalf("pink %v -> %v (hue %.0f°)", pink, out, hue)
	}
}
