package main

import (
	"image"
	"math"
)

// Skin in people photos is gamut mapped holding hue before lightness.
//
// Pale skin sits just under panel white after the people path's stretch (L*
// 59-68 on the lounge), where the only light coloured ink is yellow: pink
// needs red ink, which is dark (L* 27). The closest-colour map weights
// lightness 9x, so it kept those faces light and turned them yellow (hue
// 55-85° -> 95-110°: Claire & Chiren, Sabrina, Mum & Dad Do Country). People
// accept a face a little darker far more readily than a yellow or grey one,
// so inside faces out-of-reach warm colours use skinDEWeights: lightness 6x
// (against 9x) and hue 12x (against 2x). Hue is held first and chroma is
// what gives: a pale cheek stays light and faintly pink, about 4 L* darker
// than the usual map. Lightness 3x / hue 6x kept more chroma but took faces
// 7-8 L* darker, and dark low-chroma skin reads brown: Mum Casual looked like
// an 1880s print against her yellow curtains.
var skinDEWeights = deWeights{L: 6, H: 12}

// skinMapWeight is how much a colour inside a face takes the skin map: any
// warm colour (hue up to about 140°) with some chroma. A narrower skin-hue
// gate left a forehead highlight (hue 95-105°, yellower than the skin round
// it) on the old map, a hard-edged yellow island in a pink face (Sabrina).
// Neutrals (teeth, the whites of the eyes) and cool colours (irises) keep
// the usual map.
func skinMapWeight(lab [3]float64) float64 {
	a, b := lab[1], lab[2]
	c := math.Hypot(a, b)
	if c < 3 {
		return 0
	}
	hue := math.Atan2(b, a) * 180 / math.Pi
	hw := smoothstep01((hue+20)/20) * smoothstep01((150-hue)/20)
	return hw * smoothstep01((c-3)/6)
}

// faceWeights is a soft mask over the faces Apple Vision finds in img: 1
// over an ellipse round each face box (raised a little to take in the
// forehead), falling smoothly to 0 by half as far again. nil when Vision is
// unavailable or finds no face.
func faceWeights(img image.Image) func(x, y int) float64 {
	boxes, ok := visionFaceBoxes(img, peopleMinFaceConf)
	if !ok || len(boxes) == 0 {
		return nil
	}
	b := img.Bounds()
	W, H := float64(b.Dx()), float64(b.Dy())
	return func(x, y int) float64 {
		best := 0.0
		for _, f := range boxes {
			cx, cy := (f.x+f.w/2)*W, (f.y+0.45*f.h)*H
			rx, ry := 0.75*f.w*W, 0.9*f.h*H
			dx, dy := (float64(x-b.Min.X)-cx)/rx, (float64(y-b.Min.Y)-cy)/ry
			best = max(best, 1-smoothstep01((math.Sqrt(dx*dx+dy*dy)-1)/0.5))
		}
		return best
	}
}

// applyGamutMapPeople is applyGamutMap with skin in faces mapped by
// skinDEWeights, blended by the face mask and skinMapWeight.
func applyGamutMapPeople(img image.Image, pal [][3]float64, faces func(x, y int) float64) image.Image {
	if faces == nil {
		return applyGamutMap(img, pal)
	}
	if len(pal) < 4 || len(pal) > 8 {
		return img
	}
	h := inkHullFor(pal)
	h.skinOnce.Do(h.buildSkinTable)
	return labMap(img, func(x, y int, lab *[3]float64) bool {
		if h.contains(h.enc(*lab), gamutMapTol) {
			return false
		}
		m := h.mapped(*lab)
		if w := skinMapWeight(*lab); w > 0 {
			if w *= faces(x, y); w > 0 {
				s := mappedIn(h.skinTable, *lab)
				for k := range 3 {
					m[k] += w * (s[k] - m[k])
				}
			}
		}
		*lab = m
		return true
	})
}
