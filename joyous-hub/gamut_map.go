package main

import (
	"image"
	"math"
	"sync"
)

// Gamut mapping onto what the panel can actually make.
//
// Error diffusion can only reproduce a colour that is an average of its inks:
// a point inside the convex hull of the ink colours, in the RGB space the
// dither averages in. Asked for a colour outside that hull, the leftover error
// has nowhere to go; it builds up and then flips between inks, so smooth
// gradients break into flat blocks with hard edges (a colour-cube test chart
// showed it on every panel), and the average drifts (pink skin and lipstick
// on the 28.5" came out orange-tan or pale, depending on which inks the error
// settled on).
//
// So every out-of-reach colour is replaced, before dithering, by the closest
// colour the inks can mix (gamut_minde.go: LAB distance with lightness
// weighted most, so a too-vivid pink becomes the panel's red + white pink, not
// dark red). Colours already in reach are not touched. The older map, along a
// line towards neutral at constant hue (mapIntoInkHull), kept hue exactly but
// left colours the panel has no ink near (pink, magenta, bright green) almost
// grey; it remains for A/B ("[hue map]").

// inkHull is the convex hull of a palette's ink colours (0-255 RGB), as
// half-spaces n·x <= d.
type inkHull struct {
	n            [][3]float64
	d            []float64
	black, white [3]float64 // ink RGB (0-255)
	blackL       float64
	whiteL       float64
	lut          *gamutLUT
	tableOnce    sync.Once
	table        [][3]float32 // see buildMapTable
	hueOnce      sync.Once
	hueTable     [][3]float32 // TEMP A/B
	surf         *hullSurface
	pal          [][3]float64
	linear       bool // TEMP A/B "[linear]": coordinates are linear light x255
}

// enc converts LAB to the hull's coordinates; dec converts back.
func (h *inkHull) enc(lab [3]float64) [3]float64 {
	if h.linear {
		c := labToLinearRGB(lab)
		return [3]float64{c[0] * 255, c[1] * 255, c[2] * 255}
	}
	return labTo255(lab)
}

func (h *inkHull) dec(rgb [3]float64) [3]float64 {
	if h.linear {
		return linearRGBToLab([3]float64{rgb[0] / 255, rgb[1] / 255, rgb[2] / 255})
	}
	return srgbToLAB(unitRGB(rgb))
}

func lin255(v float64) float64 {
	v = math.Max(0, math.Min(255, v)) / 255
	if v <= 0.04045 {
		return v / 12.92 * 255
	}
	return math.Pow((v+0.055)/1.055, 2.4) * 255
}

func enc255(v float64) float64 {
	v = math.Max(0, math.Min(255, v)) / 255
	if v <= 0.0031308 {
		return 12.92 * v * 255
	}
	return (1.055*math.Pow(v, 1/2.4) - 0.055) * 255
}

func linearPalette(pal [][3]float64) [][3]float64 {
	out := make([][3]float64, len(pal))
	for i, c := range pal {
		out[i] = [3]float64{lin255(c[0]), lin255(c[1]), lin255(c[2])}
	}
	return out
}

var inkHullCache sync.Map // [8][3]float64 -> *inkHull

func inkHullFor(pal [][3]float64) *inkHull { return inkHullForSpace(pal, false) }

// inkHullForSpace: with linear, pal is the encoded palette and the hull is
// built on its linear-light values.
func inkHullForSpace(pal [][3]float64, linear bool) *inkHull {
	var key [9][3]float64
	copy(key[:], pal)
	if linear {
		key[8][0] = 1
	}
	if v, ok := inkHullCache.Load(key); ok {
		return v.(*inkHull)
	}
	v, _ := inkHullCache.LoadOrStore(key, buildInkHull(pal, linear))
	return v.(*inkHull)
}

// buildInkHull finds the hull's faces by brute force (a palette has at most
// eight inks): a triple of inks is a face when every other ink lies on one
// side of its plane.
func buildInkHull(pal [][3]float64, linear bool) *inkHull {
	lut := gamutLUTFor(pal)
	if linear {
		pal = linearPalette(pal)
	}
	h := &inkHull{
		linear: linear,
		lut:    lut,
		pal:    pal,
		black:  pal[0],
		white:  pal[1],
	}
	h.blackL, h.whiteL = h.dec(pal[0])[0], h.dec(pal[1])[0]
	const eps = 1e-6
	n := len(pal)
	for i := range n {
		for j := i + 1; j < n; j++ {
			for k := j + 1; k < n; k++ {
				u := sub3(pal[j], pal[i])
				v := sub3(pal[k], pal[i])
				nrm := cross3(u, v)
				l := math.Sqrt(dot3(nrm, nrm))
				if l < eps {
					continue // collinear
				}
				nrm = [3]float64{nrm[0] / l, nrm[1] / l, nrm[2] / l}
				d := dot3(nrm, pal[i])
				pos, neg := false, false
				for m := range n {
					s := dot3(nrm, pal[m]) - d
					if s > 1e-4 {
						pos = true
					} else if s < -1e-4 {
						neg = true
					}
				}
				switch {
				case pos && neg:
					continue // not a face
				case pos: // others above: flip so inside is n·x <= d
					nrm = [3]float64{-nrm[0], -nrm[1], -nrm[2]}
					d = -d
				}
				h.n = append(h.n, nrm)
				h.d = append(h.d, d)
			}
		}
	}
	return h
}

// contains reports whether rgb (0-255, may be outside that range) is inside
// the hull, within tol.
func (h *inkHull) contains(rgb [3]float64, tol float64) bool {
	for f, nrm := range h.n {
		if dot3(nrm, rgb) > h.d[f]+tol {
			return false
		}
	}
	return true
}

// labTo255 converts LAB to unclipped sRGB-encoded 0-255 (the dither's space).
func labTo255(lab [3]float64) [3]float64 {
	lin := labToLinearRGB(lab)
	var out [3]float64
	for k, v := range lin {
		a := math.Abs(v)
		var e float64
		if a <= 0.0031308 {
			e = 12.92 * a
		} else {
			e = 1.055*math.Pow(a, 1/2.4) - 0.055
		}
		out[k] = math.Copysign(e, v) * 255
	}
	return out
}

const (
	gamutMapTol   = 0.5  // RGB units: inside within this counts as reachable
	gamutMapSteps = 20   // bisection steps along the line to the anchor
	gamutMapCuspC = 20.0 // C* (from the panel's grey) by which the anchor is the cusp
	// gamutMapMaxDL caps how far the anchor's lightness moves from the
	// colour's: lightness reads first. At 10, violet and magenta (whose
	// cusps are very dark) went nearly black and the cube's light blue face
	// rendered darker than its dark yellow one; at 0, bright yellow (cusp
	// just under white) faded to near white (C* 12). 5 keeps the faces in
	// order and yellow at C* 32.
	gamutMapMaxDL = 5.0
)

// panelGrey is the panel's own grey at lightness L: the mix of its black and
// white inks (a point on the RGB segment between them, so always reachable)
// with that L*, clamped to the segment's ends.
func (h *inkHull) panelGrey(L float64) [3]float64 {
	lo, hi := 0.0, 1.0
	for range 24 {
		mid := (lo + hi) / 2
		if h.dec(lerp3(h.black, h.white, mid))[0] < L {
			lo = mid
		} else {
			hi = mid
		}
	}
	return h.dec(lerp3(h.black, h.white, (lo+hi)/2))
}

// neutralAnchor is the reachable colour nearest true neutral at lightness L:
// true neutral itself where the inks can make it, so a colour moved towards it
// keeps its hue exactly and gives up only chroma. Below that (the 28.5"'s
// black ink is a dark blue, C* 18, so it has no true neutral under L* 23), it
// is the first reachable point on the way from true neutral to the panel's
// grey, which is always reachable; the result is continuous in L.
//
// Anchoring at the panel's grey everywhere turned out-of-reach colours blue:
// the lounge's grey is b* -8 at L* 30, the 28.5"'s -12, and the straight line
// towards it carried pink balls to hue 294° and Mum's lipstick to 332°.
func (h *inkHull) neutralAnchor(L float64) [3]float64 {
	n := [3]float64{L, 0, 0}
	if h.contains(h.enc(n), gamutMapTol) {
		return n
	}
	g := h.panelGrey(L)
	lo, hi := 0.0, 1.0 // fraction of the way from n to g
	for range gamutMapSteps {
		mid := (lo + hi) / 2
		if h.contains(h.enc(lerp3(n, g, mid)), gamutMapTol) {
			hi = mid
		} else {
			lo = mid
		}
	}
	return lerp3(n, g, hi)
}

// mapIntoInkHull moves lab onto the hull's surface along the line to the
// reachable colour nearest neutral (neutralAnchor), if it is outside; ok is
// false if it was already inside.
func (h *inkHull) mapIntoInkHull(lab [3]float64) (out [3]float64, ok bool) {
	if h.contains(h.enc(lab), gamutMapTol) {
		return lab, false
	}
	// Towards the panel's grey at the hue's cusp, the lightness where the
	// panel makes that hue most saturated (dark for red, near white for
	// yellow), so a colourful out-of-reach colour gives up as little colour
	// as the inks allow, trading some lightness instead. A near-neutral one
	// keeps its lightness: a bright grey becomes white ink, a dark one black.
	// The blend by chroma keeps the mapping continuous.
	c, hb, _, _ := h.lut.polar(lab)
	w := smoothstep01(c / gamutMapCuspC)
	shift := w * (h.lut.cusp[hb] - lab[0])
	shift = math.Max(-gamutMapMaxDL, math.Min(gamutMapMaxDL, shift))
	anchor := h.neutralAnchor(lab[0] + shift)
	lo, hi := 0.0, 1.0 // fraction of the way from anchor to lab
	for range gamutMapSteps {
		mid := (lo + hi) / 2
		p := lerp3(anchor, lab, mid)
		if h.contains(h.enc(p), gamutMapTol) {
			lo = mid
		} else {
			hi = mid
		}
	}
	return lerp3(anchor, lab, lo), true
}

// The mapping depends only on the palette, so it is tabulated once per
// palette on a LAB grid (mapped colour per node; identity inside the hull)
// and interpolated trilinearly for out-of-reach pixels; the per-pixel cost is
// the inside test and a table lookup.
const (
	gmLStep  = 2.0
	gmABStep = 4.0
	gmNL     = 51 // L* 0..100
	gmNAB    = 65 // a*, b* -128..128
)

func (h *inkHull) buildMapTable() { h.table = h.buildTable(true) }

// buildHueTable is the hue-preserving line map (TEMP A/B: "[hue map]").
func (h *inkHull) buildHueTable() { h.hueTable = h.buildTable(false) }

func (h *inkHull) buildTable(minDE bool) [][3]float32 {
	table := make([][3]float32, gmNL*gmNAB*gmNAB)
	if minDE {
		h.surf = h.buildSurface(h.pal)
	}
	parallelRows(gmNL, func(l0, l1 int) {
		for li := l0; li < l1; li++ {
			for ai := range gmNAB {
				for bi := range gmNAB {
					lab := [3]float64{float64(li) * gmLStep, float64(ai)*gmABStep - 128, float64(bi)*gmABStep - 128}
					var out [3]float64
					if minDE {
						out = lab
						if !h.contains(h.enc(lab), gamutMapTol) {
							out = h.surf.nearest(lab)
						}
					} else {
						out, _ = h.mapIntoInkHull(lab)
					}
					table[(li*gmNAB+ai)*gmNAB+bi] = [3]float32{float32(out[0]), float32(out[1]), float32(out[2])}
				}
			}
		}
	})
	return table
}

// mapped returns the tabulated mapping of lab (trilinear).
func (h *inkHull) mapped(lab [3]float64) [3]float64 { return mappedIn(h.table, lab) }

func mappedIn(table [][3]float32, lab [3]float64) [3]float64 {
	fl := math.Max(0, math.Min(gmNL-1.001, lab[0]/gmLStep))
	fa := math.Max(0, math.Min(gmNAB-1.001, (lab[1]+128)/gmABStep))
	fb := math.Max(0, math.Min(gmNAB-1.001, (lab[2]+128)/gmABStep))
	l0, a0, b0 := int(fl), int(fa), int(fb)
	tl, ta, tb := fl-float64(l0), fa-float64(a0), fb-float64(b0)
	var out [3]float64
	for dl := range 2 {
		wl := 1 - tl
		if dl == 1 {
			wl = tl
		}
		for da := range 2 {
			wa := 1 - ta
			if da == 1 {
				wa = ta
			}
			for db := range 2 {
				wb := 1 - tb
				if db == 1 {
					wb = tb
				}
				v := table[((l0+dl)*gmNAB+a0+da)*gmNAB+b0+db]
				w := wl * wa * wb
				out[0] += w * float64(v[0])
				out[1] += w * float64(v[1])
				out[2] += w * float64(v[2])
			}
		}
	}
	return out
}

// applyGamutMap maps every out-of-reach pixel onto the palette's hull.
// TEMP A/B: dither headroom. Mapped onto the inks' full reach, the most vivid
// blues of a colour wheel landed exactly on the blue ink, (0, 84, 132): a
// target that is an ink can only be drawn as 100% that ink, so the lounge
// showed a solid blue patch with no white in it while every other hue was a
// textured blend. "[headroom]" maps into a smaller reach, each colour ink
// pulled 20% of the way to the panel's grey at its own lightness; "[tint]"
// pulls it 20% of the way to the white ink instead.
const gamutHeadroom = 0.2

var headroomCache sync.Map // [9][3]float64 (palette + mode) -> [][3]float64

func headroomPalette(pal [][3]float64, toWhite bool) [][3]float64 {
	var key [9][3]float64
	copy(key[:], pal)
	if toWhite {
		key[8][0] = 1
	}
	if v, ok := headroomCache.Load(key); ok {
		return v.([][3]float64)
	}
	full := inkHullFor(pal)
	out := append([][3]float64(nil), pal...)
	for i := 2; i < len(pal); i++ {
		g := pal[1]
		if !toWhite {
			g = labTo255(full.panelGrey(srgbToLAB(unitRGB(pal[i]))[0]))
		}
		out[i] = lerp3(pal[i], g, gamutHeadroom)
	}
	v, _ := headroomCache.LoadOrStore(key, out)
	return v.([][3]float64)
}

func applyGamutMap(img image.Image, pal [][3]float64, tempHue, tempAlign, tempHeadroom, tempTint, tempLinear bool) image.Image {
	if len(pal) < 4 || len(pal) > 8 {
		return img
	}
	if tempHeadroom || tempTint {
		pal = headroomPalette(pal, tempTint)
	}
	h := inkHullForSpace(pal, tempLinear)
	h.tableOnce.Do(h.buildMapTable)
	table := h.table
	if tempHue {
		h.hueOnce.Do(h.buildHueTable)
		table = h.hueTable
	}
	if tempAlign {
		// The warp moves in-reach colours too: every pixel goes through it.
		table = h.alignTable()
		return labMap(img, func(_, _ int, lab *[3]float64) bool {
			*lab = mappedIn(table, *lab)
			return true
		})
	}
	return labMap(img, func(_, _ int, lab *[3]float64) bool {
		if h.contains(h.enc(*lab), gamutMapTol) {
			return false
		}
		*lab = mappedIn(table, *lab)
		return true
	})
}

func sub3(a, b [3]float64) [3]float64 { return [3]float64{a[0] - b[0], a[1] - b[1], a[2] - b[2]} }
func dot3(a, b [3]float64) float64    { return a[0]*b[0] + a[1]*b[1] + a[2]*b[2] }
func cross3(a, b [3]float64) [3]float64 {
	return [3]float64{a[1]*b[2] - a[2]*b[1], a[2]*b[0] - a[0]*b[2], a[0]*b[1] - a[1]*b[0]}
}
func lerp3(a, b [3]float64, t float64) [3]float64 {
	return [3]float64{a[0] + t*(b[0]-a[0]), a[1] + t*(b[1]-a[1]), a[2] + t*(b[2]-a[2])}
}
