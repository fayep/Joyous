package main

import "math"

// Warm interiors with people are rendered as the eye saw them, adapted to the
// room's light.
//
// Under tungsten light the eye adapts: the brightest surfaces read as white
// and skin as skin, so on a monitor such a photo looks right though its
// whites are yellow (C* 25-40). On a panel the white ink is the reference
// instead, and the same colours read yellow: skin went sallow (hue 55-85° in
// the photo, 95-110° on the panel: Claire & Chiren, Sabrina, Mum Casual),
// cream curtains and rugs went yellow, and the brightest highlights came out
// as nearly solid yellow ink (Claire & Chiren's paws and rug: C* 31 on the
// lounge). So these photos are adapted to their own white, the mean of their
// brightest 2%, by a von Kries scaling with exponent warmWhiteStrength: a
// partial adaptation, as the eye's is under coloured light. At 0.9 the
// cream curtains behind Mum Casual went a cool grey-lavender.
//
// Only people photos with no real whites. A photo with real whites already
// shows its white, and warm casts elsewhere (sunsets, golden hour) are the
// light the photo is about (auto white balance leaves warm casts alone for
// that reason).
//
// Tried and dropped: gamut mapping light warm colours holding hue instead of
// lightness (in faces, then everywhere, then in warm interiors). It kept skin
// pink but drew pale tints with dark red dots, which read red on landscapes,
// went brown when it darkened faces, left highlights yellow, and seamed
// faces where its hue band ended.
const warmWhiteStrength = 0.6

// Real whites: at least realWhiteFrac of the photo at L* >= realWhiteL and
// C* <= realWhiteC. Warm interiors have 0-0.7% (Claire & Chiren, Mum Casual,
// Sabrina); an outdoor shot with sky or white paint has several percent (Mum
// & Dad Do Country: 19%).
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

// warmWhiteGains returns linear-RGB gains that partly neutralise a warm
// interior's light, keeping a grey's luminance: the white is the mean of the
// brightest 2% of the photo (whatever their colour: in a tungsten interior
// the brightest surfaces are its whites), and strength is the von Kries
// exponent. ok is false if that white is not warm.
func warmWhiteGains(li *labImage, strength float64) (g [3]float64, ok bool) {
	g = [3]float64{1, 1, 1}
	const bins = 1001
	var hist [bins]int
	for _, p := range li.lab {
		hist[max(0, min(bins-1, int(p[0]*10)))]++
	}
	want := len(li.lab) / 50
	bin, seen := bins-1, 0
	for ; bin > 0 && seen < want; bin-- {
		seen += hist[bin]
	}
	thr := float64(bin) / 10
	var e [3]float64
	var sb, n float64
	for _, p := range li.lab {
		if p[0] < thr {
			continue
		}
		c := labToLinearRGB(p)
		for k := range 3 {
			e[k] += c[k]
		}
		sb += p[2]
		n++
	}
	if n == 0 || sb/n <= 0 {
		return g, false
	}
	lum := 0.2126*e[0] + 0.7152*e[1] + 0.0722*e[2]
	if lum <= 0 || e[0] <= 0 || e[1] <= 0 || e[2] <= 0 {
		return g, false
	}
	for k := range 3 {
		g[k] = math.Pow(lum/e[k], strength)
	}
	norm := 0.2126*g[0] + 0.7152*g[1] + 0.0722*g[2]
	for k := range 3 {
		g[k] /= norm
	}
	return g, true
}
