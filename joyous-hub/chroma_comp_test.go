package main

import (
	"image"
	"math"
	"testing"
)

// The lounge reproduces yellow almost fully and loses most of its blue and
// red, so compensation must boost blue and red more than yellow, and never
// reduce chroma.
func TestChromaGainsFollowPanelLoss(t *testing.T) {
	lounge := [][3]float64{{30, 33, 50}, {151, 165, 163}, {166, 156, 26}, {108, 34, 27}, {0, 84, 132}, {52, 97, 87}}
	g := chromaGainsFor(lounge, false)
	if g != chromaGainsFor(lounge, false) {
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

// Compensation never pushes a colour beyond what the panel can mix: past
// that the dither collapses it to solid ink and shading is lost.
func TestChromaCompensationStopsAtPanelReach(t *testing.T) {
	lounge := [][3]float64{{30, 33, 50}, {151, 165, 163}, {166, 156, 26}, {108, 34, 27}, {0, 84, 132}, {52, 97, 87}}
	pipe := standardColorPipeline()
	pipe.chromaGains = chromaGainsFor(lounge, false)
	pipe.chromaCap = gamutLUTFor(lounge)
	g := pipe.chromaCap
	// a mid denim blue, in reach before the boost
	li := &labImage{rect: image.Rect(0, 0, 1, 1), lab: [][3]float64{{38, -2, -28}}, alpha: []uint8{255}, photo: true}
	c0, h, _, _ := g.polar(li.lab[0])
	cm := g.at(38, h)
	out := ApplyLABProcessing(li, pipe, lounge, false).(*labImage).lab[0]
	c1, _, _, _ := g.polar(out)
	if c1 > math.Max(cm, c0)+0.5 {
		t.Fatalf("boosted to C %.1f, beyond the panel's reach %.1f (was %.1f)", c1, cm, c0)
	}
}
