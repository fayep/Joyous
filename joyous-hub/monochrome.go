package main

import "math"

// Black-and-white photos are detected from their colour rather than tags, and
// rendered in the panel's own grey (black and white ink only): the silver,
// slightly blue look of the panel's neutral axis, with no coloured ink as
// noise and no white balance or chroma compensation inventing colour.
//
// A photo is monochrome when, in its central 80% (logos and the edge of a
// photographed print's frame are often coloured), 98% of pixels are within
// C* 7 of the photo's mean tint. On the library the three photos tagged bw
// score 0.2, 2.4 and 5.9; the most muted colour photo (a snow scene with a
// purple scarf) scores 8.6. A strongly toned print (mean tint above C* 8,
// e.g. sepia) is left as colour so its toning survives.
const (
	monoBorder  = 0.10
	monoQuant   = 0.98
	monoMaxC    = 7.0
	monoMaxTint = 8.0
	monoStep    = 3 // sample every 3rd pixel each way
)

func isMonochrome(li *labImage) bool {
	w, h := li.rect.Dx(), li.rect.Dy()
	x0, x1 := int(monoBorder*float64(w)), w-int(monoBorder*float64(w))
	y0, y1 := int(monoBorder*float64(h)), h-int(monoBorder*float64(h))
	if x1-x0 < 4 || y1-y0 < 4 {
		return false
	}
	var sa, sb, n float64
	for y := y0; y < y1; y += monoStep {
		for x := x0; x < x1; x += monoStep {
			if p := li.lab[y*w+x]; p[0] > 15 && p[0] < 90 {
				sa += p[1]
				sb += p[2]
				n++
			}
		}
	}
	if n == 0 {
		return false
	}
	ta, tb := sa/n, sb/n
	if math.Hypot(ta, tb) > monoMaxTint {
		return false
	}
	// Share of sampled pixels further than monoMaxC from the tint.
	var far, total float64
	for y := y0; y < y1; y += monoStep {
		for x := x0; x < x1; x += monoStep {
			p := li.lab[y*w+x]
			if math.Hypot(p[1]-ta, p[2]-tb) >= monoMaxC {
				far++
			}
			total++
		}
	}
	return far <= (1-monoQuant)*total
}

// desaturated returns li with every pixel's chroma removed.
func desaturated(li *labImage) *labImage {
	return li.mapped(func(_, _ int, p *[3]float64) bool {
		p[1], p[2] = 0, 0
		return true
	})
}
