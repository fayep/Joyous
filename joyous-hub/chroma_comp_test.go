package main

import "testing"

// The lounge reproduces yellow almost fully and loses most of its blue and
// red, so compensation must boost blue and red more than yellow, and never
// reduce chroma.
func TestChromaGainsFollowPanelLoss(t *testing.T) {
	lounge := [][3]float64{{30, 33, 50}, {151, 165, 163}, {166, 156, 26}, {108, 34, 27}, {0, 84, 132}, {52, 97, 87}}
	g := chromaGainsFor(lounge)
	if g != chromaGainsFor(lounge) {
		t.Fatal("gains should be cached per palette")
	}
	for i, k := range g {
		if k < 1 || k > chromaGainMax {
			t.Fatalf("gain %d = %.2f outside [1, %.1f]", i, k, chromaGainMax)
		}
	}
	yellow, blue, red := g[6], g[17], g[1] // 90°, 255°, 15°
	if !(blue > yellow+0.2 && red > yellow+0.2) {
		t.Fatalf("expected blue (%.2f) and red (%.2f) boosted well above yellow (%.2f)", blue, red, yellow)
	}
}
