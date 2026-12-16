package main

import (
	"image"
	"image/color"
	"math"
	"testing"
)

func testGradient(w, h int) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			img.SetRGBA(x, y, color.RGBA{uint8(40 + 3*x), uint8(60 + 2*y), uint8(150 - x - y), 255})
		}
	}
	return img
}

func solidRGBA(w, h int, c color.RGBA) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for i := 0; i < len(img.Pix); i += 4 {
		img.Pix[i], img.Pix[i+1], img.Pix[i+2], img.Pix[i+3] = c.R, c.G, c.B, c.A
	}
	return img
}

// A crop inside the photo is cropped and resized as before: no padding.
func TestCropFitInsidePhotoIsUnchanged(t *testing.T) {
	img := testGradient(80, 60)
	crop := CropRect{X: 0.1, Y: 0.2, W: 0.5, H: 0.5}
	got := cropFit(img, crop, 40, 30, frameFillWhite)
	if _, padded := got.(*paddedImage); padded {
		t.Fatal("a crop inside the photo was padded")
	}
	want := asRGBA(resizeTo(applyCrop(img, crop), 40, 30))
	if string(asRGBA(got).Pix) != string(want.Pix) {
		t.Fatal("cropFit differs from applyCrop + resizeTo")
	}
}

// A portrait photo in a landscape crop twice its width: the photo fills the
// middle half and the sides are the frame colour.
func TestCropFitPadsBesideThePhoto(t *testing.T) {
	red := color.RGBA{200, 30, 30, 255}
	img := solidRGBA(30, 40, red)
	got, ok := cropFit(img, CropRect{X: -0.5, Y: 0, W: 2, H: 1}, 80, 40, frameFillBlack).(*paddedImage)
	if !ok {
		t.Fatal("not padded")
	}
	if want := image.Rect(20, 0, 60, 40); got.content != want {
		t.Fatalf("photo at %v, want %v", got.content, want)
	}
	if c := got.RGBAAt(5, 20); c != frameFillBlack {
		t.Fatalf("padding %v, want black", c)
	}
	if c := got.RGBAAt(40, 20); c != red {
		t.Fatalf("photo %v, want %v", c, red)
	}
}

// Only the photo is dithered (so a white border can't change how it is
// processed), and the padding is the frame's ink exactly.
func TestPaddedDitherProcessesOnlyThePhoto(t *testing.T) {
	pal := PaletteSamsungDisplay[:]
	photo := testGradient(40, 40)
	p := cropFit(photo, CropRect{X: -0.5, Y: 0, W: 2, H: 1}, 80, 40, frameFillWhite).(*paddedImage)
	pipe := standardColorPipeline()
	got := StuckiTwoPalette(p, pal, pipe, false, stuckiOptionsSamsung(pipe))
	sub := image.NewRGBA(image.Rect(0, 0, p.content.Dx(), p.content.Dy()))
	for y := range sub.Bounds().Dy() {
		for x := range sub.Bounds().Dx() {
			sub.SetRGBA(x, y, p.RGBAAt(p.content.Min.X+x, p.content.Min.Y+y))
		}
	}
	want := StuckiTwoPalette(sub, pal, pipe, false, stuckiOptionsSamsung(pipe))
	for y := range got {
		for x := range got[y] {
			if image.Pt(x, y).In(p.content) {
				if got[y][x] != want[y-p.content.Min.Y][x-p.content.Min.X] {
					t.Fatalf("photo dot (%d,%d) differs from the photo dithered alone", x, y)
				}
			} else if got[y][x] != 1 {
				t.Fatalf("padding dot (%d,%d) is ink %d, want white (1)", x, y, got[y][x])
			}
		}
	}
}

// Turning a padded image onto a panel turns its photo rect with it, and an
// overlay drawn over the padding keeps its ink.
func TestPaddedImageRotatesAndKeepsOverlays(t *testing.T) {
	red := color.RGBA{200, 30, 30, 255}
	p := cropFit(solidRGBA(30, 40, red), CropRect{X: -0.5, Y: 0, W: 2, H: 1}, 80, 40, frameFillWhite)
	r, ok := rotate90CCW(p).(*paddedImage)
	if !ok {
		t.Fatal("rotation dropped the padding")
	}
	if want := image.Rect(0, 20, 40, 60); r.content != want {
		t.Fatalf("rotated photo at %v, want %v", r.content, want)
	}
	if c := r.RGBAAt(20, 40); c != red {
		t.Fatalf("rotated photo pixel %v, want red", c)
	}
	drawn := asRGBA(r)
	drawn.SetRGBA(5, 5, color.RGBA{0, 0, 0, 255}) // overlay text over the padding
	o := withPadding(r, drawn)
	idx := ditherPadded(o.(*paddedImage), PaletteSamsungDisplay[:], func(img image.Image) [][]byte {
		rows := make([][]byte, img.Bounds().Dy())
		for y := range rows {
			rows[y] = make([]byte, img.Bounds().Dx())
		}
		return rows
	})
	if idx[5][5] != 0 {
		t.Fatalf("overlay over the padding is ink %d, want black (0)", idx[5][5])
	}
}

// With no crop saved, a frame shows the whole photo, centred.
func TestFitCropShowsTheWholePhoto(t *testing.T) {
	portrait := image.NewRGBA(image.Rect(0, 0, 30, 40))
	if got, want := fitCrop(portrait, 160, 90), (CropRect{X: -0.6851851851851851, Y: 0, W: 2.3703703703703702, H: 1}); math.Abs(got.X-want.X) > 1e-9 || math.Abs(got.W-want.W) > 1e-9 || got.Y != 0 || got.H != 1 {
		t.Fatalf("portrait in 16:9: %+v, want %+v", got, want)
	}
	landscape := image.NewRGBA(image.Rect(0, 0, 160, 90))
	got := fitCrop(landscape, 3, 4)
	if got.X != 0 || got.W != 1 || math.Abs(got.Y+got.H/2-0.5) > 1e-9 || got.H <= 1 {
		t.Fatalf("16:9 in 3:4: %+v, want full width, centred, taller than the photo", got)
	}
	if c := fitCrop(landscape, 16, 9); cropOutsidePhoto(c) {
		t.Fatalf("a photo already the frame's shape got bars: %+v", c)
	}
}

// A saved crop wider or taller than the photo is centred on that axis, and
// one no larger than the photo on an axis stays within it.
func TestCentreOverflow(t *testing.T) {
	got := centreOverflow(CropRect{X: -0.9, Y: 0.1, W: 2, H: 0.5})
	if got.X != -0.5 || got.Y != 0.1 {
		t.Fatalf("wide crop %+v: want x -0.5, y unchanged", got)
	}
	got = centreOverflow(CropRect{X: 0.2, Y: 0, W: 0.5, H: 1.5})
	if got.X != 0.2 || got.Y != -0.25 {
		t.Fatalf("tall crop %+v: want x unchanged, y -0.25", got)
	}
	// No larger than the photo on an axis: kept within it there.
	got = centreOverflow(CropRect{X: -0.6, Y: 0.9, W: 0.8, H: 0.3})
	if got.X != 0 || math.Abs(got.Y-0.7) > 1e-12 {
		t.Fatalf("crop hanging off the photo %+v: want x 0, y 0.7", got)
	}
}
