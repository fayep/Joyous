package main

import (
	"image"
	"image/color"
)

// labImage is an image held as float CIELAB, so the render pipeline converts
// sRGB -> LAB once at the start and back once before dithering, instead of
// every stage converting the whole image in and out (and rounding it to 8-bit
// in between). It implements image.Image, so stages written against
// image.Image accept it; the LAB primitives (labMap, labMapGrid, newLabGrid,
// labRows, labRowsParallel, asRGBA, moreColorsThan) recognise it and work on
// the floats directly. Anything else falls back to At, which converts a pixel
// at a time: correct, just slow.
type labImage struct {
	rect  image.Rectangle
	lab   [][3]float64 // row-major, rect.Dx() wide
	alpha []uint8      // nil when fully opaque
	photo bool         // source had more than 6 colours (see moreColorsThan)
}

// toLabImage converts img once (rows in parallel).
func toLabImage(img image.Image) *labImage {
	if li, ok := img.(*labImage); ok {
		return li
	}
	g := newLabGrid(img)
	li := &labImage{rect: g.rect, lab: g.lab, photo: moreColorsThan(img, 6)}
	b := g.rect
	w := b.Dx()
	if rgba, ok := img.(*image.RGBA); ok {
		for y := 0; y < b.Dy() && li.alpha == nil; y++ {
			row := rgba.Pix[rgba.PixOffset(b.Min.X, b.Min.Y+y):]
			for x := range w {
				if row[4*x+3] != 0xFF {
					li.alpha = alphaPlane(img)
					break
				}
			}
		}
	} else {
		li.alpha = alphaPlane(img)
	}
	return li
}

func alphaPlane(img image.Image) []uint8 {
	b := img.Bounds()
	a := make([]uint8, b.Dx()*b.Dy())
	opaque := true
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			_, _, _, av := img.At(x, y).RGBA()
			a[(y-b.Min.Y)*b.Dx()+(x-b.Min.X)] = uint8(av >> 8)
			if av>>8 != 0xFF {
				opaque = false
			}
		}
	}
	if opaque {
		return nil
	}
	return a
}

func (li *labImage) ColorModel() color.Model { return color.RGBAModel }
func (li *labImage) Bounds() image.Rectangle { return li.rect }

func (li *labImage) At(x, y int) color.Color {
	if !(image.Point{x, y}.In(li.rect)) {
		return color.RGBA{}
	}
	i := (y-li.rect.Min.Y)*li.rect.Dx() + (x - li.rect.Min.X)
	rgb := labToSRGB(li.lab[i])
	a := uint8(0xFF)
	if li.alpha != nil {
		a = li.alpha[i]
	}
	return color.RGBA{floatTo8(rgb[0]), floatTo8(rgb[1]), floatTo8(rgb[2]), a}
}

// toRGBA converts back to 8-bit sRGB (rows in parallel).
func (li *labImage) toRGBA() *image.RGBA {
	b := li.rect
	out := image.NewRGBA(b)
	w := b.Dx()
	parallelRows(b.Dy(), func(y0, y1 int) {
		var s labScratch
		rgb := make([][3]float64, w)
		for yy := y0; yy < y1; yy++ {
			labToSRGBRow(rgb, li.lab[yy*w:(yy+1)*w], &s)
			row := out.Pix[out.PixOffset(b.Min.X, b.Min.Y+yy):]
			for x := range w {
				a := uint8(0xFF)
				if li.alpha != nil {
					a = li.alpha[yy*w+x]
				}
				row[4*x], row[4*x+1], row[4*x+2], row[4*x+3] = floatTo8(rgb[x][0]), floatTo8(rgb[x][1]), floatTo8(rgb[x][2]), a
			}
		}
	})
	return out
}

// mapped returns a copy of li with fn applied to every pixel's LAB (rows in
// parallel); fn's "changed" result doesn't matter here, as nothing is
// re-encoded.
func (li *labImage) mapped(fn func(x, y int, lab *[3]float64) bool) *labImage {
	b := li.rect
	w := b.Dx()
	out := &labImage{rect: b, lab: make([][3]float64, len(li.lab)), alpha: li.alpha, photo: li.photo}
	parallelRows(b.Dy(), func(y0, y1 int) {
		for yy := y0; yy < y1; yy++ {
			for x := range w {
				i := yy*w + x
				p := li.lab[i]
				fn(b.Min.X+x, b.Min.Y+yy, &p)
				out.lab[i] = p
			}
		}
	})
	return out
}

// labMap applies fn to img's LAB: in place on a labImage (returning a new
// one), else via labMapImage (8-bit in and out).
func labMap(img image.Image, fn func(x, y int, lab *[3]float64) bool) image.Image {
	if li, ok := img.(*labImage); ok {
		return li.mapped(fn)
	}
	return labMapImage(img, fn)
}
