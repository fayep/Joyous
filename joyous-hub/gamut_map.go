package main

import (
	"image"
	"math"
	"sync"
)

// Gamut mapping onto what the panel can actually make.
//
// Error diffusion can only reproduce a colour that is an average of its inks.
// Side-by-side dots average as light, so that is a point inside the convex
// hull of the inks' linear-light colours. Asked for a colour outside that
// hull, the leftover error has nowhere to go; it builds up and then flips
// between inks, so smooth gradients break into flat blocks with hard edges (a
// colour-cube test chart showed it on every panel), and the average drifts
// (pink skin and lipstick on the 28.5" came out orange-tan or pale, depending
// on which inks the error settled on).
//
// So every out-of-reach colour is replaced, before dithering, by the closest
// colour the inks can mix (gamut_minde.go: distance in Oklab with lightness
// weighted most, so a too-vivid pink becomes the panel's red + white pink, not
// dark red). Colours already in reach are not touched.
//
// Until Dec 2026 the hull, the dither's error and every model of how inks mix
// averaged gamma-encoded sRGB. That model put red + blue at a dull grey-blue
// (L*25 C*14) where the eye sees purple (L*30 C*22), made light teal look
// reachable when it is not, and rendered every photo about 4.6 L* lighter
// than intended; mixes the panels could make were never attempted, and the
// most vivid blues piled onto solid blue ink.

// inkHull is the convex hull of a palette's ink colours in linear light
// (0-255), as half-spaces n·x <= d.
type inkHull struct {
	n         [][3]float64
	d         []float64
	tableOnce sync.Once
	table     [][3]float32 // see buildMapTable
	surf      *hullSurface
	warmOnce  sync.Once
	warmTable [][3]float32 // mapTable under warmDEWeights
	pal       [][3]float64 // linear light, 0-255
}

// enc converts LAB to the hull's coordinates (linear light x255); dec
// converts back.
func (h *inkHull) enc(lab [3]float64) [3]float64 {
	c := labToLinearRGB(lab)
	return [3]float64{c[0] * 255, c[1] * 255, c[2] * 255}
}

func (h *inkHull) dec(rgb [3]float64) [3]float64 {
	return linearRGBToLab([3]float64{rgb[0] / 255, rgb[1] / 255, rgb[2] / 255})
}

// lin255 decodes an sRGB channel (0-255) to linear light (0-255).
func lin255(v float64) float64 {
	v = math.Max(0, math.Min(255, v)) / 255
	if v <= 0.04045 {
		return v / 12.92 * 255
	}
	return math.Pow((v+0.055)/1.055, 2.4) * 255
}

// enc255 encodes a linear-light channel (0-255) to sRGB (0-255).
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

// inkHullFor returns the (cached) hull of an sRGB palette of up to 8 inks.
func inkHullFor(pal [][3]float64) *inkHull {
	var key [8][3]float64
	copy(key[:], pal)
	if v, ok := inkHullCache.Load(key); ok {
		return v.(*inkHull)
	}
	v, _ := inkHullCache.LoadOrStore(key, buildInkHull(linearPalette(pal)))
	return v.(*inkHull)
}

// buildInkHull finds the hull's faces by brute force (a palette has at most
// eight inks): a triple of inks is a face when every other ink lies on one
// side of its plane. pal is in linear light.
func buildInkHull(pal [][3]float64) *inkHull {
	h := &inkHull{pal: pal}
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

// contains reports whether rgb (linear light 0-255, may be outside that range) is inside
// the hull, within tol.
func (h *inkHull) contains(rgb [3]float64, tol float64) bool {
	for f, nrm := range h.n {
		if dot3(nrm, rgb) > h.d[f]+tol {
			return false
		}
	}
	return true
}

const gamutMapTol = 0.5 // linear-light units: inside within this counts as reachable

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

func (h *inkHull) buildMapTable() {
	h.surf = h.buildSurface(h.pal)
	h.table = h.mapTable(defaultDEWeights)
}

func (h *inkHull) buildWarmTable() {
	h.tableOnce.Do(h.buildMapTable)
	h.warmTable = h.mapTable(warmDEWeights)
}

func (h *inkHull) mapTable(w deWeights) [][3]float32 {
	table := make([][3]float32, gmNL*gmNAB*gmNAB)
	parallelRows(gmNL, func(l0, l1 int) {
		for li := l0; li < l1; li++ {
			for ai := range gmNAB {
				for bi := range gmNAB {
					lab := [3]float64{float64(li) * gmLStep, float64(ai)*gmABStep - 128, float64(bi)*gmABStep - 128}
					out := lab
					if !h.contains(h.enc(lab), gamutMapTol) {
						out = h.surf.nearestW(lab, w)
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
func applyGamutMap(img image.Image, pal [][3]float64) image.Image {
	return gamutMapImage(img, pal, false)
}

// gamutMapImage is applyGamutMap; with warm, out-of-reach light warm colours
// are mapped holding hue (see warm_gamut.go).
func gamutMapImage(img image.Image, pal [][3]float64, warm bool) image.Image {
	if len(pal) < 4 || len(pal) > 8 {
		return img
	}
	h := inkHullFor(pal)
	if warm {
		h.warmOnce.Do(h.buildWarmTable)
	} else {
		h.tableOnce.Do(h.buildMapTable)
	}
	return labMap(img, func(_, _ int, lab *[3]float64) bool {
		if h.contains(h.enc(*lab), gamutMapTol) {
			return false
		}
		m := h.mapped(*lab)
		if warm {
			if w := warmMapWeight(*lab); w > 0 {
				s := mappedIn(h.warmTable, *lab)
				for k := range 3 {
					m[k] += w * (s[k] - m[k])
				}
			}
		}
		*lab = m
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
