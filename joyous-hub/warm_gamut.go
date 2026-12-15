package main

import "math"

// Light warm colours in people photos without real whites are gamut mapped
// holding hue before lightness.
//
// Near panel white the only light coloured ink is yellow: pink and peach need
// red ink, which is dark (L* 27 on the lounge). The closest-colour map
// weights lightness 9x, so it kept light warm colours light and swung their
// hue to yellow: pale skin (55-85° in the photo, 95-110° on the panel:
// Claire & Chiren, Sabrina, Mum Casual) and the cream curtains and beige rugs
// round it. Out-of-reach warm colours (hue about 50-100°) use warmDEWeights
// instead, lightness 6x and hue 12x: the hue is held and chroma is what
// gives, so they stay light and come out as pale warm tints, about 4 L* under
// the usual map.
//
// Only in people photos with no real whites (warm interiors). Holding hue
// replaces yellow dots with dark red ones, and on landscapes that read red on
// the panel (Instow Sand Dunes' clouds and grass went peach and orange) though
// the colour model put their hue on the photo's; a photo with real whites
// already shows the panel's white, and its warm tones are left alone.
//
// Tried and dropped: holding hue for skin only, inside Apple Vision's face
// boxes or person segmentation (corrected skin clashed with the yellow round
// it); lightness 3x / hue 6x (faces went 7-8 L* darker and read brown: Mum
// Casual looked like an 1880s print); hues down to -10° (reds and oranges,
// which were right, went 3° redder).
var warmDEWeights = deWeights{L: 6, H: 12}

// warmMapWeight is how much a colour takes the warm map: hues about 50-100°
// (skin, peach, tan, cream) with some chroma, tapered over 15° either side.
// Reds, oranges, yellows, neutrals and cool colours keep the usual map.
func warmMapWeight(lab [3]float64) float64 {
	a, b := lab[1], lab[2]
	c := math.Hypot(a, b)
	if c < 3 {
		return 0
	}
	hue := math.Atan2(b, a) * 180 / math.Pi
	hw := smoothstep01((hue-35)/15) * smoothstep01((115-hue)/15)
	return hw * smoothstep01((c-3)/6)
}

// Real whites: at least realWhiteFrac of the photo at L* >= realWhiteL and
// C* <= realWhiteC. On the people photos the warm map was made for (warm
// interiors) the share is 0-0.7%; an outdoor shot with sky or white paint has
// several percent (Mum & Dad Do Country: 19%).
const (
	realWhiteL    = 85.0
	realWhiteC    = 6.0
	realWhiteFrac = 0.01
)

// hasRealWhites reports whether at least realWhiteFrac of li is near-neutral
// white.
func hasRealWhites(li *labImage) bool {
	n := 0
	for _, p := range li.lab {
		if p[0] >= realWhiteL && math.Hypot(p[1], p[2]) <= realWhiteC {
			n++
		}
	}
	return float64(n) >= realWhiteFrac*float64(len(li.lab))
}
