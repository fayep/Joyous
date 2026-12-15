package main

import "math"

// Light warm colours are gamut mapped holding hue before lightness.
//
// Near panel white the only light coloured ink is yellow: pink and peach need
// red ink, which is dark (L* 27 on the lounge). The closest-colour map
// weights lightness 9x, so it kept light warm colours light and swung their
// hue to yellow: pale skin (55-85° in the photo, 95-110° on the panel:
// Claire & Chiren, Sabrina, Mum & Dad Do Country), cream curtains, beige
// rugs, pale wood and sunset skies all came out yellow. Out-of-reach warm
// colours use warmDEWeights instead, lightness 6x and hue 12x: the hue is
// held and chroma is what gives, so they stay light and come out as pale
// warm tints, about 4 L* under the usual map.
//
// Tried first and dropped: the same map for skin only, inside Apple Vision's
// face boxes and person segmentation. Corrected skin then clashed with the
// yellow left everywhere else, and holding hue for every warm colour measured
// better on the 26-photo set (ΔE00 within the panel's range: lounge 6.49 ->
// 6.30, 28.5" 5.97 -> 5.71). Lightness 3x / hue 6x kept more chroma but took
// faces 7-8 L* darker, and dark low-chroma skin reads brown (Mum Casual
// looked like an 1880s print).
var warmDEWeights = deWeights{L: 6, H: 12}

// warmMapWeight is how much a colour takes the warm map: hues from about
// -10° (pinks) to 140° (yellow-greens) with some chroma, tapered at the
// edges. Neutrals and cool colours keep the usual map.
func warmMapWeight(lab [3]float64) float64 {
	a, b := lab[1], lab[2]
	c := math.Hypot(a, b)
	if c < 3 {
		return 0
	}
	hue := math.Atan2(b, a) * 180 / math.Pi
	hw := smoothstep01((hue+20)/20) * smoothstep01((150-hue)/20)
	return hw * smoothstep01((c-3)/6)
}
