package main

import (
	"image"
	"image/color"
	"math"
	"testing"
)

func gamutTestPalette() [][3]float64 { p := standardColorPipeline(); return p.SamsungDisplay[:] }

// gamutOne returns the colour as stored (8-bit sRGB, so out-of-sRGB input is
// already clipped) and after the roll-off.
func gamutOne(t *testing.T, pal [][3]float64, lab [3]float64) (in, out [3]float64) {
	t.Helper()
	rgb := labToSRGB(lab)
	img := image.NewRGBA(image.Rect(0, 0, 1, 1))
	img.SetRGBA(0, 0, color.RGBA{floatTo8(rgb[0]), floatTo8(rgb[1]), floatTo8(rgb[2]), 255})
	toLAB := func(c color.RGBA) [3]float64 {
		return srgbToLAB([3]float64{float64(c.R) / 255, float64(c.G) / 255, float64(c.B) / 255})
	}
	return toLAB(img.RGBAAt(0, 0)), toLAB(applyGamutCompression(img, pal, false).(*image.RGBA).RGBAAt(0, 0))
}

// Bright, oversaturated yellow (a sun's halo) is pulled into what white and
// yellow ink can mix, at the same L*; darker yellow and bright orange are
// left alone.
func TestGamutCompressionTargetsBrightYellows(t *testing.T) {
	pal := gamutTestPalette()
	white := srgbToLAB(unitRGB(pal[1]))[0]
	chroma := func(l [3]float64) float64 { return math.Hypot(l[1], l[2]) }

	glow, got := gamutOne(t, pal, [3]float64{white - 3, -2, 85}) // hue ~91°, far past yellow ink at this L*
	if chroma(got) >= chroma(glow)-10 {
		t.Fatalf("bright yellow chroma %.1f -> %.1f: want it compressed", chroma(glow), chroma(got))
	}
	if math.Abs(got[0]-glow[0]) > 1.5 {
		t.Fatalf("L* moved %.1f -> %.1f: roll-off should hold lightness", glow[0], got[0])
	}

	if dark, got := gamutOne(t, pal, [3]float64{white - 35, -2, 45}); math.Abs(chroma(got)-chroma(dark)) > 1.5 {
		t.Fatalf("dark yellow changed: %.1f -> %.1f", chroma(dark), chroma(got))
	}

	// hue ~54°: no bright orange mix exists
	if orange, got := gamutOne(t, pal, [3]float64{white - 4, 40, 55}); math.Abs(chroma(got)-chroma(orange)) > 1.5 {
		t.Fatalf("bright orange changed: %.1f -> %.1f (should keep clipping, not pale)", chroma(orange), chroma(got))
	}
}

// The 28.5"'s eight inks get the roll-off too.
func TestGamutCompressionEightInks(t *testing.T) {
	pal := paletteInkJoy28Display[:]
	white := srgbToLAB(unitRGB(pal[1]))[0]
	glow, got := gamutOne(t, pal, [3]float64{white - 3, -2, 85})
	if c0, c1 := math.Hypot(glow[1], glow[2]), math.Hypot(got[1], got[2]); c1 >= c0-10 {
		t.Fatalf("28.5\" bright yellow chroma %.1f -> %.1f: want it compressed", c0, c1)
	}
}

// Greyscale and other palettes pass through untouched.
func TestGamutCompressionSkipsOtherPalettes(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	img.SetRGBA(0, 0, color.RGBA{255, 240, 60, 255})
	if out := applyGamutCompression(img, [][3]float64{{0, 0, 0}, {255, 255, 255}}, false); out != image.Image(img) {
		t.Fatal("two-ink palette should be a no-op")
	}
}

// In people photos, out-of-reach skin is compressed towards what the inks
// can mix at the same hue (the dither alone slid it towards yellow); outside
// people photos it is left alone.
func TestGamutSkinCorrectionPeopleOnly(t *testing.T) {
	pal := gamutTestPalette()
	g := gamutLUTFor(pal)
	white := srgbToLAB(unitRGB(pal[1]))[0]
	peach := [3]float64{white - 18, 16, 26} // light, saturated skin
	run := func(people bool) (in, out [3]float64) {
		rgb := labToSRGB(peach)
		img := image.NewRGBA(image.Rect(0, 0, 1, 1))
		img.SetRGBA(0, 0, color.RGBA{floatTo8(rgb[0]), floatTo8(rgb[1]), floatTo8(rgb[2]), 255})
		toLAB := func(c color.RGBA) [3]float64 {
			return srgbToLAB([3]float64{float64(c.R) / 255, float64(c.G) / 255, float64(c.B) / 255})
		}
		return toLAB(img.RGBAAt(0, 0)), toLAB(applyGamutCompression(img, pal, people).(*image.RGBA).RGBAAt(0, 0))
	}
	in, out := run(true)
	c0, h0, _, _ := g.polar(in)
	c1, h1, _, _ := g.polar(out)
	if c1 >= c0-2 {
		t.Fatalf("people skin chroma %.1f -> %.1f: want it compressed", c0, c1)
	}
	if d := (h1 - h0 + gamutHBins) % gamutHBins; d > 2 && d < gamutHBins-2 {
		t.Fatalf("skin hue bin moved %d -> %d: compression must keep hue", h0, h1)
	}
	if in, out := run(false); math.Abs(math.Hypot(out[1], out[2])-math.Hypot(in[1], in[2])) > 1 {
		t.Fatal("skin changed in a non-people photo")
	}
}

// A light red the panel can't reach is darkened towards its red ink (so it is
// drawn with red ink, not red mixed with white); skin and reachable reds stay.
func TestDarkenOutOfReachReds(t *testing.T) {
	ij28 := [][3]float64{{26, 39, 64}, {155, 168, 164}, {168, 156, 20}, {113, 28, 20}, {0, 88, 144}, {43, 95, 71}, {152, 154, 105}, {127, 72, 39}}
	g := gamutLUTFor(ij28)
	run := func(lab [3]float64) [3]float64 {
		li := &labImage{rect: image.Rect(0, 0, 1, 1), lab: [][3]float64{lab}, alpha: []uint8{255}, photo: true}
		return darkenOutOfReachReds(li, g).(*labImage).lab[0]
	}
	lips := [3]float64{30.6, 21.4, 2.0} // Mum & Dad HQ lips going into the 28.5" dither
	if got := run(lips); got[0] >= lips[0]-2 || got[0] < lips[0]-redDarkenMax-0.01 {
		t.Fatalf("lips L* %.1f -> %.1f: want darker by 2..%.0f", lips[0], got[0], redDarkenMax)
	}
	for _, keep := range [][3]float64{
		{39.9, 17.2, 13.2}, // cheek (hue 38°)
		{25.0, 20.0, 5.0},  // a dark red already in reach
	} {
		if got := run(keep); got != keep {
			t.Fatalf("%v changed to %v", keep, got)
		}
	}
}
