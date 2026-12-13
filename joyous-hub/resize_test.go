package main

import (
	"image"
	"image/color"
	"testing"

	xdraw "golang.org/x/image/draw"
)

// resizeCatmullRom stays within one level of x/image/draw's CatmullRom for
// enlarging, shrinking, alpha and YCbCr sources.
func TestResizeCatmullRomMatchesXDraw(t *testing.T) {
	rgba := image.NewRGBA(image.Rect(3, 7, 3+157, 7+93))
	for y := rgba.Rect.Min.Y; y < rgba.Rect.Max.Y; y++ {
		for x := rgba.Rect.Min.X; x < rgba.Rect.Max.X; x++ {
			a := uint8(255)
			if x%17 == 0 {
				a = 128
			}
			c := color.NRGBA{uint8(x * 13), uint8(y * 29), uint8(x*y + 5), a}
			rgba.Set(x, y, c)
		}
	}
	ycc := image.NewYCbCr(image.Rect(0, 0, 160, 120), image.YCbCrSubsampleRatio420)
	for i := range ycc.Y {
		ycc.Y[i] = uint8(i * 7)
	}
	for i := range ycc.Cb {
		ycc.Cb[i], ycc.Cr[i] = uint8(i*3), uint8(255-i*5)
	}
	for _, src := range []image.Image{rgba, ycc} {
		for _, sz := range [][2]int{{311, 201}, {61, 37}, {160, 45}} {
			want := image.NewRGBA(image.Rect(0, 0, sz[0], sz[1]))
			xdraw.CatmullRom.Scale(want, want.Bounds(), src, src.Bounds(), xdraw.Src, nil)
			got := resizeCatmullRom(src, sz[0], sz[1])
			if got.Bounds() != want.Bounds() {
				t.Fatalf("bounds %v, want %v", got.Bounds(), want.Bounds())
			}
			for i := range want.Pix {
				d := int(got.Pix[i]) - int(want.Pix[i])
				if d < -1 || d > 1 {
					t.Fatalf("%T -> %v: byte %d is %d, x/image/draw %d", src, sz, i, got.Pix[i], want.Pix[i])
				}
			}
		}
	}
}
