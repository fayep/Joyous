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

func skinHueWeight(h int) float64 {
	deg := float64(h)*2 + 1
	return smoothstep01((deg-(gamutSkinHueLo-gamutSkinHueFade))/gamutSkinHueFade) *
		smoothstep01(((gamutSkinHueHi+gamutSkinHueFade)-deg)/gamutSkinHueFade)
}

// applyGamutCompression compresses out-of-gamut chroma (see above) in img,
// already in panel L* range and on the panel grey axis. people enables the
// skin-hue correction. It applies to six-ink palettes (Samsung, 10" and 13"
// InkJoy) and eight-ink ones (28.5": adds orange and olive; reMarkable Paper
// Pro: adds cyan and magenta); other palettes pass through unchanged.
func applyGamutCompression(img image.Image, pal [][3]float64, people bool) image.Image {
	if len(pal) != 6 && len(pal) != 8 {
		return img
	}
	g := gamutLUTFor(pal)
	cusp := &g.cusp
	var hiHue, skinHue [gamutHBins]float64
	for h := range gamutHBins {
		hiHue[h] = smoothstep01((cusp[h] - (g.whiteL - gamutCuspOff)) / (gamutCuspOff - gamutCuspFull))
		if people {
			skinHue[h] = gamutSkinStrength * skinHueWeight(h)
		}
	}
	img = labMap(img, func(_, _ int, lab *[3]float64) bool {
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
	return darkenOutOfReachReds(img, g)
}

// Reds the panel can't reach at their lightness are darkened towards the
// lightness where it reaches furthest at that hue (its red ink's), by at most
// redDarkenMax L*. The only strong red ink on these panels is dark (L*~25),
// so a lighter red has to be mixed with white and comes out pale and pink:
// Mum's lipstick in Mum & Dad HQ rendered at L* 35.6 on the 28.5", paler
// than her foundation, while her darker cardigan (and a shadowed red sofa
// on the lounge) rendered as nearly solid red ink. Darkened, her lips match
// the cardigan (hue 23° each, L* 27.5 vs 25.0). Over 23 photos colour error
// improves slightly (lounge 6.51 -> 6.44, 28.5" 6.25 -> 6.16) for a lightness
// change of 0.1 L* on average. Skin (hue ~38° here) is left alone.
const (
	redDarkenHueLo = -30.0 // source hue band (degrees from neutral)
	redDarkenHueHi = 20.0  // lips ~5°, red cardigan ~10°, cheeks ~38° (going into the dither)
	redDarkenMax   = 8.0   // L*
	redDarkenMinC  = 8.0
)

func darkenOutOfReachReds(img image.Image, g *gamutLUT) image.Image {
	return labMap(img, func(_, _ int, lab *[3]float64) bool {
		if hue := math.Atan2(lab[2], lab[1]) * 180 / math.Pi; hue < redDarkenHueLo || hue > redDarkenHueHi ||
			math.Hypot(lab[1], lab[2]) < redDarkenMinC {
			return false
		}
		c, h, _, _ := g.polar(*lab)
		if c <= g.at(lab[0], h) || g.cusp[h] >= lab[0] {
			return false
		}
		L := lab[0]
		for L > g.cusp[h] && L > lab[0]-redDarkenMax && g.at(L, h) < c {
			L -= 0.5
		}
		if L >= lab[0] {
			return false
		}
		lab[0] = L
		return true
	})
}
