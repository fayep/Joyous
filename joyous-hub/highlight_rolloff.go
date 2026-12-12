package main

import (
	"image"
	"math"
	"sync"
)

// Highlight roll-off: soft gamut compression in the bright end.
//
// The panel's brightest colours are mixes of white and yellow ink (yellow is
// nearly as light as white on every panel), so a bright, saturated glow (a
// sunset sun's halo) lies far outside what the dither can mix. Every such
// pixel clipped to solid yellow ink, leaving a flat yellow band between the
// white disc and the sky: solarisation (Symonds Yat, Dec 2026). Here chroma
// above rolloffKnee of the panel's reachable chroma at that L*/hue is
// compressed smoothly into it, so the glow fades white -> pale yellow ->
// yellow instead. Only the bright end (within rolloffZone L* of panel white)
// is touched; darker saturated colours keep clipping as before.
const (
	rolloffKnee     = 0.6  // fraction of reachable chroma left untouched
	rolloffZoneFull = 8.0  // L* below panel white where roll-off is full
	rolloffZoneOff  = 22.0 // L* below panel white where it fades out
	rolloffCuspFull = 6.0  // hue's cusp within this L* of white: full roll-off
	rolloffCuspOff  = 14.0 // ... beyond this: none (orange, red, blue, green)
	gamutLBins      = 101  // L* 0..100
	gamutHBins      = 180  // 2° hue bins
)

// gamutLUT is the max chroma the dither can reach per (L*, hue) bin: the
// convex hull of the inks in the RGB space the error diffusion averages in.
type gamutLUT [gamutLBins][gamutHBins]float64

var gamutLUTCache sync.Map // palette key -> *gamutLUT

func gamutLUTFor(pal [][3]float64) *gamutLUT {
	var key [8][3]float64 // zero-padded; len(pal) is 6 or 8 (see applyHighlightRolloff)
	copy(key[:], pal)
	if v, ok := gamutLUTCache.Load(key); ok {
		return v.(*gamutLUT)
	}
	lut := &gamutLUT{}
	n := len(pal)
	const steps = 16
	w := make([]int, n)
	var rec func(i, left int)
	add := func() {
		var rgb [3]float64
		for k := range n {
			f := float64(w[k]) / steps
			rgb[0] += f * pal[k][0]
			rgb[1] += f * pal[k][1]
			rgb[2] += f * pal[k][2]
		}
		lab := srgbToLAB(unitRGB(rgb))
		li := int(math.Round(lab[0]))
		if li < 0 || li >= gamutLBins {
			return
		}
		c := math.Hypot(lab[1], lab[2])
		hi := hueBin(lab[1], lab[2])
		if c > lut[li][hi] {
			lut[li][hi] = c
		}
	}
	rec = func(i, left int) {
		if i == n-1 {
			w[i] = left
			add()
			return
		}
		for v := 0; v <= left; v++ {
			w[i] = v
			rec(i+1, left-v)
		}
	}
	rec(0, steps)
	// Fill sparse bins: the hull is convex, so take the max over a small
	// neighbourhood (±2 L*, ±3 hue bins) as the reachable chroma.
	var out gamutLUT
	for l := range gamutLBins {
		for h := range gamutHBins {
			m := 0.0
			for dl := -2; dl <= 2; dl++ {
				ll := l + dl
				if ll < 0 || ll >= gamutLBins {
					continue
				}
				for dh := -3; dh <= 3; dh++ {
					m = max(m, lut[ll][(h+dh+gamutHBins)%gamutHBins])
				}
			}
			out[l][h] = m
		}
	}
	gamutLUTCache.Store(key, &out)
	return &out
}

func hueBin(a, b float64) int {
	h := math.Atan2(b, a) * 180 / math.Pi
	if h < 0 {
		h += 360
	}
	return int(h/2) % gamutHBins
}

// gamutCusp returns, per hue bin, the L* at which the palette reaches its
// most saturated colour (the cusp).
func gamutCusp(lut *gamutLUT) [gamutHBins]float64 {
	var cusp [gamutHBins]float64
	for h := range gamutHBins {
		best := -1.0
		for l := range gamutLBins {
			if lut[l][h] > best {
				best, cusp[h] = lut[l][h], float64(l)
			}
		}
	}
	return cusp
}

func (lut *gamutLUT) at(l float64, h int) float64 {
	li := int(math.Round(l))
	if li < 0 || li >= gamutLBins {
		return 0
	}
	return lut[li][h]
}

// applyHighlightRolloff compresses out-of-reach chroma in the bright end of
// img (already in panel L* range) into what the palette can mix, at constant
// L*, for hues the panel can mix brightly (those whose cusp, their most
// saturated mix, lies near white: the yellows, since yellow ink is nearly as
// light as white). Other hues are left to clip as before: bright orange has no
// bright mix (red ink is dark), and desaturating it at constant L* paled it to
// white in hard-edged islands; pulling it towards its cusp instead browned the
// whole sunset sky.
//
// Only for the colour panels: six inks (Samsung, 10" and 13" InkJoy) or
// eight (28.5": adds a dark orange and a light olive). The reMarkable's greys
// have no chroma to roll off into.
func applyHighlightRolloff(img image.Image, pal [][3]float64) image.Image {
	if len(pal) != 6 && len(pal) != 8 {
		return img
	}
	lut := gamutLUTFor(pal)
	cusp := gamutCusp(lut)
	white := srgbToLAB(unitRGB(pal[1]))[0]
	var hueW [gamutHBins]float64
	for h := range gamutHBins {
		hueW[h] = smoothstep01((cusp[h] - (white - rolloffCuspOff)) / (rolloffCuspOff - rolloffCuspFull))
	}
	return labMapImage(img, func(_, _ int, lab *[3]float64) bool {
		w := smoothstep01((lab[0] - (white - rolloffZoneOff)) / (rolloffZoneOff - rolloffZoneFull))
		if w <= 0 {
			return false
		}
		h := hueBin(lab[1], lab[2])
		if w *= hueW[h]; w <= 0 {
			return false
		}
		c := math.Hypot(lab[1], lab[2])
		cmax := lut.at(lab[0], h)
		knee := rolloffKnee * cmax
		if c <= knee || cmax <= 0 {
			return false
		}
		span := cmax - knee
		cc := knee + span*(1-math.Exp(-(c-knee)/span))
		s := (c + w*(cc-c)) / c
		lab[1] *= s
		lab[2] *= s
		return true
	})
}

func smoothstep01(t float64) float64 {
	t = max(0, min(1, t))
	return t * t * (3 - 2*t)
}
