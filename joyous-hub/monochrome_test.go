package main

import (
	"image"
	"image/color"
	"testing"
)

// greyScene: a grey gradient with optional colour in a corner (a logo) or in
// the centre (the subject), and an optional overall tint.
func greyScene(corner, centre color.RGBA, tintR, tintB int) *image.RGBA {
	const w, h = 200, 150
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			v := uint8(30 + x)
			c := color.RGBA{uint8(min(255, int(v)+tintR)), v, uint8(max(0, int(v)-tintB)), 255}
			switch {
			case corner.A != 0 && x < 15 && y > h-15:
				c = corner
			case centre.A != 0 && x > 80 && x < 120 && y > 60 && y < 90: // 6% of the frame
				c = centre
			}
			img.SetRGBA(x, y, c)
		}
	}
	return img
}

func TestIsMonochrome(t *testing.T) {
	logo := color.RGBA{40, 90, 200, 255}
	for _, tc := range []struct {
		name string
		img  *image.RGBA
		want bool
	}{
		{"grey", greyScene(color.RGBA{}, color.RGBA{}, 0, 0), true},
		{"grey with coloured logo in the corner", greyScene(logo, color.RGBA{}, 0, 0), true},
		{"grey with slight print tint", greyScene(color.RGBA{}, color.RGBA{}, 4, 4), true},
		{"coloured subject", greyScene(color.RGBA{}, color.RGBA{150, 40, 160, 255}, 0, 0), false},
		{"sepia toned", greyScene(color.RGBA{}, color.RGBA{}, 30, 30), false},
	} {
		if got := isMonochrome(toLabImage(tc.img)); got != tc.want {
			t.Errorf("%s: isMonochrome = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// A black-and-white photo is dithered with black and white ink only.
func TestMonochromeUsesBlackAndWhiteOnly(t *testing.T) {
	img := greyScene(color.RGBA{40, 90, 200, 255}, color.RGBA{}, 0, 0)
	pipe := standardColorPipeline()
	for _, row := range StuckiTwoPalette(img, PaletteInkJoyDisplay[:], pipe, false, stuckiOptionsPhoto(pipe)) {
		for _, v := range row {
			if v > 1 {
				t.Fatalf("ink %d used in a black-and-white photo", v)
			}
		}
	}
}
