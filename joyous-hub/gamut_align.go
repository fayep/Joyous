package main

import (
	"math"
	"sync"
)

// Hue alignment (TEMP A/B: "[align]"). The closest-colour map sends every
// vivid azure, blue and violet to the same place, the blue ink, so the colour
// discs showed a flat blue patch, and cyan (nearest: pale grey) vanished. Here
// the photo's hue circle is first warped so sRGB's primaries and secondaries
// land on the panel's own: red, yellow, green and blue on the inks, cyan on
// the green + blue mix. Magenta is a deliberate exception: the panel's red +
// blue mix sits almost on its blue (lounge 285° vs 265°), so magenta aims 25°
// short of the red ink instead, keeping pink a red + white pink rather than
// mauve; violet takes the red + blue mixes. The warped colour then goes onto
// the closest reachable colour with hue weighted heavily (alignWH), so the
// warped hue is held but lightness can give (the lounge's vivid yellow is only
// L*63; held at L*, bright yellow went grey). Near-neutral colours are warped less (smoothstep of C*/alignFullC).

const (
	alignMagentaOffset = 25.0 // magenta's target: this far short of the red ink
	alignFullC         = 20.0 // C* by which the warp applies fully
	alignWH            = 8.0  // ΔH² weight: the warped hue is held, lightness may give
)

var srgbAnchorHues = func() [6]float64 {
	var h [6]float64
	for i, c := range [6][3]float64{{1, 0, 0}, {1, 1, 0}, {0, 1, 0}, {0, 1, 1}, {0, 0, 1}, {1, 0, 1}} {
		h[i] = labHue(srgbToLAB(c))
	}
	return h
}()

func labHue(l [3]float64) float64 {
	h := math.Atan2(l[2], l[1]) * 180 / math.Pi
	if h < 0 {
		h += 360
	}
	return h
}

type hueWarp struct{ src, dst [7]float64 } // unwrapped, increasing; [6] = [0]+360

// newHueWarp maps sRGB R, Y, G, C, B, M onto the palette's red, yellow,
// green, green+blue mix, blue, and red minus alignMagentaOffset (palette
// order: black, white, yellow, red, blue, green, ...).
func newHueWarp(pal [][3]float64, dec func([3]float64) [3]float64) *hueWarp {
	ink := func(i int) float64 { return labHue(dec(pal[i])) }
	mix := func(i, j int) float64 { return labHue(dec(lerp3(pal[i], pal[j], 0.5))) }
	dst := [6]float64{ink(3), ink(2), ink(5), mix(5, 4), ink(4), ink(3) - alignMagentaOffset}
	w := &hueWarp{}
	for i := range 6 {
		w.src[i] = srgbAnchorHues[i]
		w.dst[i] = dst[i]
	}
	// Unwrap both to increasing sequences starting at red.
	for i := 1; i < 6; i++ {
		for w.src[i] < w.src[i-1] {
			w.src[i] += 360
		}
		for w.dst[i] <= w.dst[i-1] {
			w.dst[i] += 360
		}
	}
	w.src[6], w.dst[6] = w.src[0]+360, w.dst[0]+360
	return w
}

func (w *hueWarp) at(h float64) float64 {
	for h < w.src[0] {
		h += 360
	}
	for h >= w.src[6] {
		h -= 360
	}
	for i := range 6 {
		if h < w.src[i+1] {
			t := (h - w.src[i]) / (w.src[i+1] - w.src[i])
			return math.Mod(w.dst[i]+t*(w.dst[i+1]-w.dst[i]), 360)
		}
	}
	return h
}

func (h *inkHull) aligned(lab [3]float64, warp *hueWarp) [3]float64 {
	c := math.Hypot(lab[1], lab[2])
	if c > 1e-6 {
		h0 := labHue(lab)
		dh := math.Mod(warp.at(h0)-h0+540, 360) - 180
		hn := (h0 + smoothstep01(c/alignFullC)*dh) * math.Pi / 180
		lab = [3]float64{lab[0], c * math.Cos(hn), c * math.Sin(hn)}
	}
	if h.contains(labTo255(lab), gamutMapTol) {
		return lab
	}
	return h.surf.nearestW(lab, minDEwL, alignWH)
}

type alignTables struct {
	once  sync.Once
	table [][3]float32
}

var alignCache sync.Map // *inkHull -> *alignTables

func (h *inkHull) alignTable() [][3]float32 {
	v, _ := alignCache.LoadOrStore(h, &alignTables{})
	at := v.(*alignTables)
	at.once.Do(func() {
		h.tableOnce.Do(h.buildMapTable) // builds h.surf
		warp := newHueWarp(h.pal, h.dec)
		at.table = make([][3]float32, gmNL*gmNAB*gmNAB)
		parallelRows(gmNL, func(l0, l1 int) {
			for li := l0; li < l1; li++ {
				for ai := range gmNAB {
					for bi := range gmNAB {
						lab := [3]float64{float64(li) * gmLStep, float64(ai)*gmABStep - 128, float64(bi)*gmABStep - 128}
						o := h.aligned(lab, warp)
						at.table[(li*gmNAB+ai)*gmNAB+bi] = [3]float32{float32(o[0]), float32(o[1]), float32(o[2])}
					}
				}
			}
		})
	})
	return at.table
}
