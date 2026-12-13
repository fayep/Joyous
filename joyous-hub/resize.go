package main

import (
	"image"
	"image/draw"
	"math"
)

// resizeCatmullRom scales img to w x h with a separable Catmull-Rom kernel,
// rows in parallel. It uses the same kernel and weight distribution as
// golang.org/x/image/draw's CatmullRom.Scale (support 2, widened when
// shrinking so every source pixel contributes), which was single-threaded
// and ~1.2 s per 28.5" photo on m1ni. The source is first converted to 8-bit
// RGBA (x/image/draw's YCbCr fast paths work from 16-bit RGB instead), so
// results can differ from it by about a level.
func resizeCatmullRom(img image.Image, w, h int) *image.RGBA {
	src := toRGBAParallel(img)
	sb := src.Bounds()
	sw, sh := sb.Dx(), sb.Dy()
	xs := catmullRomTaps(int32(w), int32(sw))
	ys := catmullRomTaps(int32(h), int32(sh))

	// Horizontal pass: every source row to w columns.
	tmp := make([][4]float64, w*sh)
	parallelRows(sh, func(y0, y1 int) {
		for y := y0; y < y1; y++ {
			row := src.Pix[src.PixOffset(sb.Min.X, sb.Min.Y+y):]
			out := tmp[y*w : (y+1)*w]
			for x, t := range xs {
				var acc [4]float64
				for _, c := range t.contribs {
					p := row[4*c.coord : 4*c.coord+4 : 4*c.coord+4]
					acc[0] += float64(p[0]) * c.weight
					acc[1] += float64(p[1]) * c.weight
					acc[2] += float64(p[2]) * c.weight
					acc[3] += float64(p[3]) * c.weight
				}
				for i := range acc {
					acc[i] *= t.invTotal
				}
				out[x] = acc
			}
		}
	})

	// Vertical pass: to h rows.
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	parallelRows(h, func(y0, y1 int) {
		for y := y0; y < y1; y++ {
			t := ys[y]
			row := dst.Pix[dst.PixOffset(0, y):]
			for x := range w {
				var acc [4]float64
				for _, c := range t.contribs {
					p := tmp[int(c.coord)*w+x]
					acc[0] += p[0] * c.weight
					acc[1] += p[1] * c.weight
					acc[2] += p[2] * c.weight
					acc[3] += p[3] * c.weight
				}
				a := clampRound8(acc[3] * t.invTotal)
				for i := range 3 {
					// Premultiplied: colour can't exceed alpha.
					v := clampRound8(acc[i] * t.invTotal)
					if v > a {
						v = a
					}
					row[4*x+i] = v
				}
				row[4*x+3] = a
			}
		}
	})
	return dst
}

func clampRound8(v float64) uint8 {
	if v <= 0 {
		return 0
	}
	if v >= 255 {
		return 255
	}
	return uint8(v + 0.5)
}

type resampleContrib struct {
	coord  int32
	weight float64
}

type resampleTaps struct {
	contribs []resampleContrib
	invTotal float64
}

// catmullRomTaps mirrors x/image/draw's newDistrib for its CatmullRom kernel:
// the source columns (or rows) contributing to each of dw destination ones.
func catmullRomTaps(dw, sw int32) []resampleTaps {
	const support = 2.0
	at := func(t float64) float64 {
		if t < 1 {
			return (1.5*t-2.5)*t*t + 1
		}
		return ((-0.5*t+2.5)*t-4)*t + 2
	}
	scale := float64(sw) / float64(dw)
	halfWidth, argScale := support, 1.0
	if scale > 1 {
		halfWidth *= scale
		argScale = 1 / scale
	}
	out := make([]resampleTaps, dw)
	for x := range out {
		center := float64((float64(x)+0.5)*scale) - 0.5
		i := int32(math.Floor(center - halfWidth))
		if i < 0 {
			i = 0
		}
		j := int32(math.Ceil(center + halfWidth))
		if j > sw {
			j = sw
			if j < i {
				j = i
			}
		}
		total := 0.0
		var cs []resampleContrib
		for coord := i; coord < j; coord++ {
			t := math.Abs((center - float64(coord)) * argScale)
			if t >= support {
				continue
			}
			wgt := at(t)
			if wgt == 0 {
				continue
			}
			total += wgt
			cs = append(cs, resampleContrib{coord, wgt})
		}
		out[x] = resampleTaps{contribs: cs, invTotal: 1 / total}
	}
	return out
}

// toRGBAParallel converts img to *image.RGBA (bounds kept), in parallel row
// bands with the standard library's draw (each band is drawn exactly as a
// whole-image draw would draw it).
func toRGBAParallel(img image.Image) *image.RGBA {
	if rgba, ok := img.(*image.RGBA); ok {
		return rgba
	}
	b := img.Bounds()
	out := image.NewRGBA(b)
	parallelRows(b.Dy(), func(y0, y1 int) {
		r := image.Rect(b.Min.X, b.Min.Y+y0, b.Max.X, b.Min.Y+y1)
		draw.Draw(out, r, img, r.Min, draw.Src)
	})
	return out
}
