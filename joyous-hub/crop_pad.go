package main

import (
	"image"
	"image/color"
	"image/draw"
	"math"
)

// A frame with no crop saved for its shape shows the whole photo (fitCrop):
// at full height with bars beside it (pillarboxing) or at full width with bars
// above and below (letterboxing), in the frame's own colour: white on the
// Samsung and the 10" (and the other white-bordered panels), black on the
// 28.5". A centre crop cut heads off portrait photos on the landscape frames
// (Dad'07 on the lounge). A saved crop still fills the frame.
//
// Only the photo is processed and dithered. Padding processed with it would
// skew the pipeline's view of the photo (a white border is the photo's
// brightest white for the tone fit, and counts as real whites in warm_white.go),
// and the padding should be the frame's ink exactly, not a dither of it.
// So cropFit sizes the visible part of the photo into its place on the panel
// and returns a paddedImage; StuckiTwoPalette dithers its content and snaps
// every padding pixel to the nearest ink, which keeps anything drawn over the
// padding afterwards (an overlay) in black or white.

var (
	frameFillWhite = color.RGBA{255, 255, 255, 255}
	frameFillBlack = color.RGBA{0, 0, 0, 255}
)

// paddedImage is a panel image whose photo occupies content; the rest is
// padding.
type paddedImage struct {
	*image.RGBA
	content image.Rectangle
}

// fitCrop is the crop of aspect ratio w:h that just contains the whole of
// img, centred: the photo at full height with bars beside it, or at full width
// with bars above and below. A frame with no crop saved for its shape shows
// this, not a centre crop that may cut off heads.
func fitCrop(img image.Image, w, h int) CropRect {
	b := img.Bounds()
	imgAR, targetAR := float64(b.Dx())/float64(b.Dy()), float64(w)/float64(h)
	if targetAR > imgAR {
		cw := targetAR / imgAR
		return CropRect{X: (1 - cw) / 2, Y: 0, W: cw, H: 1}
	}
	ch := imgAR / targetAR
	return CropRect{X: 0, Y: (1 - ch) / 2, W: 1, H: ch}
}

// centreOverflow centres crop on any axis where it is wider or taller than
// the photo, so the frame's colour is even on both sides, and keeps it within
// the photo on any axis where it is not (a bar on one side only is no use).
func centreOverflow(crop CropRect) CropRect {
	if crop.W > 1 {
		crop.X = (1 - crop.W) / 2
	} else {
		crop.X = max(0, min(1-crop.W, crop.X))
	}
	if crop.H > 1 {
		crop.Y = (1 - crop.H) / 2
	} else {
		crop.Y = max(0, min(1-crop.H, crop.Y))
	}
	return crop
}

// cropOutsidePhoto reports whether crop extends past the photo's edges.
func cropOutsidePhoto(crop CropRect) bool {
	const eps = 1e-6
	return crop.X < -eps || crop.Y < -eps || crop.X+crop.W > 1+eps || crop.Y+crop.H > 1+eps
}

// cropFit crops img to crop (fractions of img, which may extend past its
// edges, as fitCrop's do) and sizes the result to w x h. A crop inside the photo is applyCrop
// and resizeTo; one that extends past it gives a paddedImage with the rest in
// fill.
func cropFit(img image.Image, crop CropRect, w, h int, fill color.RGBA) image.Image {
	if !cropOutsidePhoto(crop) {
		return resizeTo(applyCrop(img, crop), w, h)
	}
	canvas := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.Draw(canvas, canvas.Bounds(), &image.Uniform{fill}, image.Point{}, draw.Src)
	vx0, vy0 := max(crop.X, 0), max(crop.Y, 0)
	vx1, vy1 := min(crop.X+crop.W, 1), min(crop.Y+crop.H, 1)
	px := func(v float64) int { return int(math.Round((v - crop.X) / crop.W * float64(w))) }
	py := func(v float64) int { return int(math.Round((v - crop.Y) / crop.H * float64(h))) }
	content := image.Rect(px(vx0), py(vy0), px(vx1), py(vy1)).Intersect(canvas.Bounds())
	if vx1 > vx0 && vy1 > vy0 && !content.Empty() {
		part := resizeTo(applyCrop(img, CropRect{X: vx0, Y: vy0, W: vx1 - vx0, H: vy1 - vy0}), content.Dx(), content.Dy())
		draw.Draw(canvas, content, part, part.Bounds().Min, draw.Src)
	} else {
		content = image.Rectangle{}
	}
	return &paddedImage{RGBA: canvas, content: content}
}

// withPadding gives out (img after an operation that keeps every pixel in
// place, such as drawing an overlay) the padding of img, if it had any.
func withPadding(img, out image.Image) image.Image {
	p, ok := img.(*paddedImage)
	if !ok {
		return out
	}
	return &paddedImage{RGBA: asRGBA(out), content: p.content}
}

// ditherPadded dithers a paddedImage's photo with dither and snaps its
// padding to the nearest of pal.
func ditherPadded(p *paddedImage, pal [][3]float64, dither func(image.Image) [][]byte) [][]byte {
	b := p.Bounds()
	w, h := b.Dx(), b.Dy()
	out := make([][]byte, h)
	for y := range out {
		out[y] = make([]byte, w)
	}
	var photo [][]byte
	if !p.content.Empty() {
		sub := image.NewRGBA(image.Rect(0, 0, p.content.Dx(), p.content.Dy()))
		draw.Draw(sub, sub.Bounds(), p.RGBA, p.content.Min, draw.Src)
		photo = dither(sub)
	}
	for y := range h {
		for x := range w {
			if pt := image.Pt(x, y); pt.In(p.content) {
				out[y][x] = photo[y-p.content.Min.Y][x-p.content.Min.X]
				continue
			}
			c := p.RGBAAt(b.Min.X+x, b.Min.Y+y)
			out[y][x] = byte(nearestColor([3]float64{float64(c.R), float64(c.G), float64(c.B)}, pal))
		}
	}
	return out
}
