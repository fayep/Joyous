package main

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"testing"
	"time"
)

func decodeTestPNG(t *testing.T, b []byte) *image.RGBA {
	t.Helper()
	img, err := png.Decode(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	return asRGBA(img)
}

// overlayDiff compares an overlaid render with the clean one: every changed
// pixel must be pure black or white, and it returns their bounding box.
func overlayDiff(t *testing.T, clean, over *image.RGBA) image.Rectangle {
	t.Helper()
	if clean.Bounds() != over.Bounds() {
		t.Fatalf("bounds %v vs %v", clean.Bounds(), over.Bounds())
	}
	box := image.Rectangle{}
	b := clean.Bounds()
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			c, o := clean.RGBAAt(x, y), over.RGBAAt(x, y)
			if c == o {
				continue
			}
			if o != (color.RGBA{0, 0, 0, 255}) && o != (color.RGBA{255, 255, 255, 255}) {
				t.Fatalf("overlay pixel %d,%d is %v, not black or white", x, y, o)
			}
			box = box.Union(image.Rect(x, y, x+1, y+1))
		}
	}
	if box.Empty() {
		t.Fatal("overlay changed nothing")
	}
	return box
}

func testWeather() WeatherSnapshot {
	return WeatherSnapshot{
		TempC: 20, Condition: "Clear", City: "Testville",
		DisplayDate: time.Date(2026, 6, 20, 12, 0, 0, 0, time.UTC),
		Temperature: OverlayTemperature{Current: 20, Min: 14, Max: 22},
	}
}

// The Paper Pro dithers the photo without the overlay and stamps it on as
// black/white ink, in the bottom-left of the upright photo: portrait, or
// landscape (rotated CCW onto the panel, so bottom-right of the panel).
func TestRemarkableOverlayStampedAfterDither(t *testing.T) {
	cfg := defaultOverlayConfig()
	cfg.WeatherStyle = overlayWeatherStyleOutline
	mutate := remarkableOverlay(cfg, testWeather(), "")
	for _, tc := range []struct {
		name          string
		photo         image.Image
		meta          ImageMeta
		right, bottom bool // which half of the panel the overlay must sit in
	}{
		{"portrait", gradientPhoto(600, 800), ImageMeta{}, false, true},
		{"landscape", gradientPhoto(800, 600), ImageMeta{}, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			clean, err := encodeRemarkable(tc.photo, tc.meta, nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			over, err := encodeRemarkable(tc.photo, tc.meta, nil, mutate)
			if err != nil {
				t.Fatal(err)
			}
			box := overlayDiff(t, decodeTestPNG(t, clean), decodeTestPNG(t, over))
			c := box.Min.Add(box.Max).Div(2)
			if (c.X > remarkableW/2) != tc.right || (c.Y > remarkableH/2) != tc.bottom {
				t.Fatalf("overlay centred at %v on the %dx%d panel", c, remarkableW, remarkableH)
			}
		})
	}
}

// The Samsung stamps its overlay as black/white ink only.
func TestSamsungOverlayStampedBlackWhite(t *testing.T) {
	photo := gradientPhoto(640, 480)
	pipe := standardColorPipeline()
	cfg := defaultOverlayConfig()
	cfg.WeatherStyle = overlayWeatherStyleOutline
	clean, err := encodeSamsungPNGWithOverlay(photo, nil, pipe)
	if err != nil {
		t.Fatal(err)
	}
	over, err := encodeSamsungPNGWithOverlay(photo, func(base image.Image) image.Image {
		return drawWeatherOverlay(base, cfg, testWeather(), "Sunset", false)
	}, pipe)
	if err != nil {
		t.Fatal(err)
	}
	overlayDiff(t, decodeTestPNG(t, clean), decodeTestPNG(t, over))
}
