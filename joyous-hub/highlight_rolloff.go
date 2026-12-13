package main

import (
	"image"
	"math"
)

// Gamut compression before the dither, hue-preserving, where it helps.
//
// Colours the inks can't mix are otherwise left to the error diffusion, which
// clips in RGB and so shifts hue along with chroma. Two places that hurts:
//
//   - Skin: asked for a light peach more saturated than the inks reach at that
//     L* (the only red ink is dark), the dither slid it towards yellow (hue
//     57-69° -> 68-87°), so everyone looked olive. In people photos, skin hues
//     are compressed half way: full compression greyed skin and turned lips
//     bluish; half keeps warmth and undoes most of the yellow shift.
//   - Bright yellows near panel white: a sunset halo clipped to a flat band of
//     solid yellow ink (Symonds Yat). Hues whose most saturated mix lies near
//     white (the yellows) are compressed fully there.
//
// Everything else keeps clipping: blue skies and saturated reds look more
// vivid clipped than compressed (Instow Quay, Golden Gate went grey).
const (
	gamutKnee = 0.65

	gamutHighlightFull = 8.0  // L* below panel white: full roll-off
	gamutHighlightOff  = 22.0 // L* below panel white: none
	gamutCuspFull      = 6.0  // hue's cusp within this L* of white: full roll-off
	gamutCuspOff       = 14.0 // ... beyond this: none (orange, red, blue, green)

	gamutSkinStrength = 0.5
	gamutSkinHueLo    = 25.0 // skin hue band (degrees, from the panel grey axis)
	gamutSkinHueHi    = 85.0
	gamutSkinHueFade  = 15.0
)

func smoothstep01(t float64) float64 {
	t = max(0, min(1, t))
	return t * t * (3 - 2*t)
}

// gamutCusp returns, per hue bin, the L* at which the palette reaches its
// most saturated colour.
func gamutCusp(g *gamutLUT) [gamutHBins]float64 {
	var cusp [gamutHBins]float64
	for h := range gamutHBins {
		best := -1.0
		for l := range gamutLBins {
			if g.c[l][h] > best {
				best, cusp[h] = g.c[l][h], float64(l)
			}
		}
	}
	return cusp
}

func skinHueWeight(h int) float64 {
	deg := float64(h)*2 + 1
	return smoothstep01((deg-(gamutSkinHueLo-gamutSkinHueFade))/gamutSkinHueFade) *
		smoothstep01(((gamutSkinHueHi+gamutSkinHueFade)-deg)/gamutSkinHueFade)
}

// applyHighlightRolloff compresses out-of-gamut chroma (see above) in img,
// already in panel L* range and on the panel grey axis. people enables the
// skin-hue correction. Six-ink panels (Samsung, 10" and 13" InkJoy) and
// eight-ink ones (28.5": adds orange and olive; reMarkable Paper Pro: adds
// cyan and magenta).
func applyHighlightRolloff(img image.Image, pal [][3]float64, people bool) image.Image {
	if len(pal) != 6 && len(pal) != 8 {
		return img
	}
	g := gamutLUTFor(pal)
	cusp := gamutCusp(g)
	var hiHue, skinHue [gamutHBins]float64
	for h := range gamutHBins {
		hiHue[h] = smoothstep01((cusp[h] - (g.whiteL - gamutCuspOff)) / (gamutCuspOff - gamutCuspFull))
		if people {
			skinHue[h] = gamutSkinStrength * skinHueWeight(h)
		}
	}
	return labMap(img, func(_, _ int, lab *[3]float64) bool {
		c, h, da, db := g.polar(*lab)
		if c < 0.5 {
			return false
		}
		hw := smoothstep01((lab[0] - (g.whiteL - gamutHighlightOff)) / (gamutHighlightOff - gamutHighlightFull))
		str := max(hw*hiHue[h], skinHue[h])
		if str <= 0 {
			return false
		}
		cmax := g.at(lab[0], h)
		knee := gamutKnee * cmax
		if c <= knee {
			return false
		}
		cc := knee
		if span := cmax - knee; span > 1e-6 {
			cc = knee + span*(1-math.Exp(-(c-knee)/span))
		}
		s := (c + str*(cc-c)) / c
		na, nb := lab[1]-da, lab[2]-db
		lab[1] = na + da*s
		lab[2] = nb + db*s
		return true
	})
}
