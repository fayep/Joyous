package main

import (
	"math"
	"sync"
)

// gamutLUT is the most saturated colour the dither can mix, per (L*, hue)
// bin, measured from the panel's own grey axis (see panelNeutralAB): the
// convex hull of the inks in the RGB space the error diffusion averages in.
// The hull's surface is made of mixes of at most three inks, so every ink
// triple is sampled on a fine barycentric grid; the result is then filled so
// no bin inside the panel's L* range reads as "no colour" through sampling
// gaps (the first version, sampling all-ink mixes coarsely, had such gaps:
// skin at L*57 read as unreachable, and roll-off paled sky into islands).
const (
	gamutLBins = 101 // L* 0..100
	gamutHBins = 180 // 2° hue bins
	gamutSteps = 48  // barycentric grid per ink triple
)

type gamutLUT struct {
	c            [gamutLBins][gamutHBins]float64
	cusp         [gamutHBins]float64 // per hue: the L* of its most saturated mix
	blackL       float64
	whiteL       float64
	black, white [3]float64 // panel black/white LAB (for the neutral axis)
}

var gamutLUTCache sync.Map // [8][3]float64 palette key -> *gamutLUT

// panelNeutralAB is the panel's grey axis at L*: its black and white inks are
// not quite neutral, and adaptToPanelNeutral already shifts the image onto
// that axis, so chroma is measured from it.
func (g *gamutLUT) panelNeutralAB(l float64) (a, b float64) {
	t := 0.0
	if g.whiteL > g.blackL {
		t = max(0, min(1, (l-g.blackL)/(g.whiteL-g.blackL)))
	}
	return g.black[1] + t*(g.white[1]-g.black[1]), g.black[2] + t*(g.white[2]-g.black[2])
}

// polar returns chroma and hue bin of lab relative to the panel grey axis.
func (g *gamutLUT) polar(lab [3]float64) (c float64, h int, da, db float64) {
	na, nb := g.panelNeutralAB(lab[0])
	da, db = lab[1]-na, lab[2]-nb
	return math.Hypot(da, db), hueBin(da, db), da, db
}

func (g *gamutLUT) at(l float64, h int) float64 {
	li := int(math.Round(l))
	if li < 0 || li >= gamutLBins {
		return 0
	}
	return g.c[li][h]
}

func hueBin(a, b float64) int {
	h := math.Atan2(b, a) * 180 / math.Pi
	if h < 0 {
		h += 360
	}
	return int(h/2) % gamutHBins
}

// gamutLUTFor returns the (cached) LUT for a palette of up to eight inks.
func gamutLUTFor(pal [][3]float64) *gamutLUT {
	if len(pal) > 8 {
		panic("gamutLUTFor: palette has more than 8 inks")
	}
	var key [8][3]float64
	copy(key[:], pal)
	if v, ok := gamutLUTCache.Load(key); ok {
		return v.(*gamutLUT)
	}
	g := &gamutLUT{}
	g.black = srgbToLAB(unitRGB(pal[0]))
	g.white = srgbToLAB(unitRGB(pal[1]))
	g.blackL, g.whiteL = g.black[0], g.white[0]

	var raw [gamutLBins][gamutHBins]float64
	n := len(pal)
	for i := 0; i < n; i++ {
		for j := i + 1; j < n; j++ {
			for k := j + 1; k < n; k++ {
				for a := 0; a <= gamutSteps; a++ {
					for b := 0; a+b <= gamutSteps; b++ {
						c := gamutSteps - a - b
						fa, fb, fc := float64(a)/gamutSteps, float64(b)/gamutSteps, float64(c)/gamutSteps
						var rgb [3]float64
						for ch := range 3 {
							rgb[ch] = fa*pal[i][ch] + fb*pal[j][ch] + fc*pal[k][ch]
						}
						lab := srgbToLAB(unitRGB(rgb))
						li := int(math.Round(lab[0]))
						if li < 0 || li >= gamutLBins {
							continue
						}
						cc, h, _, _ := g.polar(lab)
						raw[li][h] = max(raw[li][h], cc)
					}
				}
			}
		}
	}
	// Smooth over sampling gaps: max over ±1 L*, ±2 hue bins.
	for l := range gamutLBins {
		for h := range gamutHBins {
			m := 0.0
			for dl := -1; dl <= 1; dl++ {
				ll := l + dl
				if ll < 0 || ll >= gamutLBins {
					continue
				}
				for dh := -2; dh <= 2; dh++ {
					m = max(m, raw[ll][(h+dh+gamutHBins)%gamutHBins])
				}
			}
			g.c[l][h] = m
		}
	}
	// Inside the panel's L* range the grey axis itself is reachable, so a
	// hue's reachable chroma never drops to zero there; bridge any remaining
	// zero runs along L* by interpolating between their neighbours.
	lo, hi := int(math.Ceil(g.blackL)), int(math.Floor(g.whiteL))
	for h := range gamutHBins {
		for l := lo; l <= hi; l++ {
			if g.c[l][h] > 0 {
				continue
			}
			p, q := l-1, l+1
			for p >= lo && g.c[p][h] == 0 {
				p--
			}
			for q <= hi && g.c[q][h] == 0 {
				q++
			}
			var cp, cq float64
			if p >= lo {
				cp = g.c[p][h]
			}
			if q <= hi {
				cq = g.c[q][h]
			}
			if p < lo {
				p, cp = l, cq
			}
			if q > hi {
				q, cq = l, cp
			}
			t := 0.5
			if q > p {
				t = float64(l-p) / float64(q-p)
			}
			g.c[l][h] = cp + t*(cq-cp)
		}
	}
	for h := range gamutHBins {
		best := -1.0
		for l := range gamutLBins {
			if g.c[l][h] > best {
				best, g.cusp[h] = g.c[l][h], float64(l)
			}
		}
	}
	v, _ := gamutLUTCache.LoadOrStore(key, g)
	return v.(*gamutLUT)
}
