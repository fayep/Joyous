package main

import (
	"image"
	"image/color"
	"math"
	"testing"
)

func detailTestPalette() [][3]float64 { p := standardColorPipeline(); return p.SamsungDisplay[:] }

// A flat field has no detail, so ColorDetail must not change the dither.
func TestColorDetailFlatFieldUnchanged(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 64, 48))
	for i := 0; i < len(img.Pix); i += 4 {
		img.Pix[i], img.Pix[i+1], img.Pix[i+2], img.Pix[i+3] = 120, 90, 60, 255
	}
	pal := detailTestPalette()
	base := stuckiOptionsSamsung(ColorPipeline{})
	base.ColorDetail, base.ColorEdges = 0, false
	with := base
	with.ColorDetail = stuckiColorDetail
	a, b := StuckiDither(img, pal, base), StuckiDither(img, pal, with)
	for y := range a {
		for x := range a[y] {
			if a[y][x] != b[y][x] {
				t.Fatalf("flat field changed at %d,%d", x, y)
			}
		}
	}
}

// Thin yellow strokes on brown: ColorDetail should make the strokes stand out
// more from the columns right beside them (where the old dither smeared the
// stroke's error), while the whole-image mean colour stays put.
func TestColorDetailSharpensThinHueStrokes(t *testing.T) {
	const w, h = 96, 96
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			c := color.RGBA{110, 80, 55, 255}
			if x%12 < 2 {
				c = color.RGBA{150, 130, 60, 255}
			}
			img.SetRGBA(x, y, c)
		}
	}
	pal := detailTestPalette()
	run := func(k float64) (contrast float64, mean [3]float64) {
		o := stuckiOptionsSamsung(ColorPipeline{})
		o.ColorDetail = k
		idx := StuckiDither(img, pal, o)
		var on, beside [3]float64
		var nOn, nBeside float64
		for y := range h {
			for x := range w {
				c := pal[idx[y][x]]
				for i := range 3 {
					mean[i] += c[i] / (w * h)
				}
				switch m := x % 12; {
				case m < 2:
					for i := range 3 {
						on[i] += c[i]
					}
					nOn++
				case m == 2 || m == 3 || m == 10 || m == 11:
					for i := range 3 {
						beside[i] += c[i]
					}
					nBeside++
				}
			}
		}
		for i := range 3 {
			d := on[i]/nOn - beside[i]/nBeside
			contrast += d * d
		}
		return math.Sqrt(contrast), mean
	}
	offC, offMean := run(0)
	onC, onMean := run(stuckiColorDetail)
	if onC < offC*1.15 {
		t.Fatalf("stroke contrast with detail %.1f, without %.1f: want >= 15%% more", onC, offC)
	}
	for i := range 3 {
		if math.Abs(onMean[i]-offMean[i]) > 6 {
			t.Fatalf("mean colour drifted: %v vs %v", onMean, offMean)
		}
	}
	t.Logf("stroke contrast %.1f -> %.1f", offC, onC)
}

func TestStuckiColorEdgeDiff(t *testing.T) {
	// Grey step: same as the luminance step.
	if d := stuckiColorEdgeDiff([3]float64{100, 100, 100}, [3]float64{130, 130, 130}, 100, 130); math.Abs(d-30) > 1e-9 {
		t.Fatalf("grey step %v, want 30", d)
	}
	// Equal-luminance hue change registers as an edge.
	a, b := [3]float64{200, 80, 80}, [3]float64{80, 113.6, 80}
	la, lb := pixelLuminanceRGB(200, 80, 80), pixelLuminanceRGB(80, 114, 80)
	if math.Abs(la-lb) > 2 {
		t.Fatalf("test colours not iso-luminant: %v %v", la, lb)
	}
	if d := stuckiColorEdgeDiff(a, b, la, lb); d < stuckiEdgeHard {
		t.Fatalf("hue edge diff %v, want >= %v", d, stuckiEdgeHard)
	}
}

// A smooth photo whose processed version has a colour step (chroma boost /
// ink affinity did that to Instow Quay's sky) must not have that step treated
// as an edge: measured on the photo, ColorEdges dithers exactly as with it
// off. Measuring on the processed image held error back at the step and left
// a dark seam across the sky.
func TestColorEdgesIgnorePipelineSteps(t *testing.T) {
	const w, h = 120, 160
	photo := image.NewRGBA(image.Rect(0, 0, w, h))
	stepped := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		f := float64(y) / (h - 1)
		r, g, b := 20+60*f, 110+50*f, 170+40*f
		pc := color.RGBA{uint8(r), uint8(g), uint8(b), 255}
		if y >= h/2 { // processed colour jumps (hue only) half way down
			r, b = r+30, b-30
		}
		sc := color.RGBA{uint8(r), uint8(g), uint8(b), 255}
		for x := range w {
			photo.SetRGBA(x, y, pc)
			stepped.SetRGBA(x, y, sc)
		}
	}
	pal := detailTestPalette()
	run := func(edges bool, measure image.Image) [][]byte {
		o := stuckiOptionsSamsung(ColorPipeline{})
		o.ColorDetail, o.ColorEdges, o.detailSrc = 0, edges, measure
		return StuckiDither(stepped, pal, o)
	}
	same := func(a, b [][]byte) bool {
		for y := range a {
			for x := range a[y] {
				if a[y][x] != b[y][x] {
					return false
				}
			}
		}
		return true
	}
	off := run(false, photo)
	if !same(off, run(true, photo)) {
		t.Fatal("colour edges measured on the smooth photo changed the dither")
	}
	if same(off, run(true, stepped)) {
		t.Fatal("test step too small: measured on the processed image it should register as an edge")
	}
}
