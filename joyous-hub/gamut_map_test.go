package main

import (
	"image"
	"math"
	"testing"
)

var testInks28 = [][3]float64{{26, 39, 64}, {155, 168, 164}, {168, 156, 20}, {113, 28, 20}, {0, 88, 144}, {43, 95, 71}, {152, 154, 105}, {127, 72, 39}}

// Every ink is inside its own hull; an out-of-reach colour maps onto the hull
// (reachable) and keeps roughly its lightness; in-reach colours are untouched.
func TestGamutMapReachable(t *testing.T) {
	h := inkHullFor(testInks28)
	for _, p := range h.pal {
		if !h.contains(p, gamutMapTol) {
			t.Fatalf("ink %v outside its own hull", p)
		}
	}
	h.tableOnce.Do(h.buildMapTable)
	magenta := [3]float64{55, 70, -40}
	if h.contains(h.enc(magenta), gamutMapTol) {
		t.Fatal("pure magenta should be out of the 28.5\"'s reach")
	}
	out := h.mapped(magenta)
	if !h.contains(h.enc(out), gamutMapTol+1) {
		t.Fatalf("mapped %v not reachable", out)
	}
	if math.Abs(out[0]-magenta[0]) > 8 {
		t.Fatalf("lightness moved %.1f -> %.1f", magenta[0], out[0])
	}
	img := image.NewRGBA(image.Rect(0, 0, 2, 1))
	img.Pix = []uint8{90, 90, 90, 255, 91, 90, 90, 255}
	if got := applyGamutMap(img, testInks28).(*image.RGBA); string(got.Pix) != string(img.Pix) {
		t.Fatalf("in-reach greys were moved: %v -> %v", img.Pix, got.Pix)
	}
}

// Red + blue side by side make purple: the average of red and blue ink in
// linear light is reachable and reads as violet, not the grey-blue an
// average of the gamma-encoded values gives.
func TestRedPlusBlueIsPurple(t *testing.T) {
	h := inkHullFor(testInks28)
	const red, blue = 3, 4
	mix := h.dec(lerp3(h.pal[red], h.pal[blue], 0.5))
	hue := math.Atan2(mix[2], mix[1]) * 180 / math.Pi
	if hue < 0 {
		hue += 360
	}
	if c := math.Hypot(mix[1], mix[2]); hue < 290 || hue > 340 || c < 15 {
		t.Fatalf("red + blue = %v (hue %.0f°, C* %.0f): want a purple", mix, hue, c)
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
	if !h.contains(h.enc(out), gamutMapTol+1) {
		t.Fatalf("mapped %v not reachable", out)
	}
	hue := math.Atan2(out[2], out[1]) * 180 / math.Pi
	if math.Abs(out[0]-pink[0]) > 7 || hue < 0 || hue > 45 || math.Hypot(out[1], out[2]) < 10 {
		t.Fatalf("pink %v -> %v (hue %.0f°)", pink, out, hue)
	}
}
