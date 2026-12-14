package main

import "image"

// adaptToPanelNeutral moves the image's neutral axis onto the panel's own
// black..white axis, the way the eye adapts to paper white. Without it the
// dither treats the panel white's tint as an error to cancel: the Samsung's
// white is slightly blue (b*≈-6) and its yellow nearly as light (L*73 vs 75),
// so DR-fitted highlights, which land at white's L*, picked up yellow dots for
// free and neutral clouds rendered as pale goldenrod patches.
//
// Since Dec 2026 only black-and-white photos use it (their silver/blue look):
// for colour photos the eye does not adapt to the panel's grey, and the
// shift turned greys and whites blue and merged nearby hues.
func adaptToPanelNeutral(img image.Image, displayPalette [][3]float64) image.Image {
	return adaptToPanelNeutralStrength(img, displayPalette, 1)
}

// adaptToPanelNeutralStrength applies the shift scaled by s (0..1).
//
// Per panel (ColorPipeline.PanelNeutral): the lounge Samsung renders colour
// photos best with none (shifted, gravel and white paint read blue and the
// two yellows of Mum & Dad @ Winery's house merged). The 28.5" InkJoy needs
// some: its red ink is orange-red, and without the shift's cool tint pink
// skin rendered orange-tan (Dad in Mum & Dad HQ, cheek hue 24° -> 39°; half
// strength 33°).
func adaptToPanelNeutralStrength(img image.Image, displayPalette [][3]float64, s float64) image.Image {
	if len(displayPalette) < 2 || s <= 0 {
		return img
	}
	black := srgbToLAB(unitRGB(displayPalette[0]))
	white := srgbToLAB(unitRGB(displayPalette[1]))
	span := white[0] - black[0]
	if span <= 0 {
		return img
	}
	return labMap(img, func(_, _ int, lab *[3]float64) bool {
		t := (lab[0] - black[0]) / span
		t = max(0, min(1, t))
		lab[1] += s * (black[1] + t*(white[1]-black[1]))
		lab[2] += s * (black[2] + t*(white[2]-black[2]))
		return true
	})
}

func unitRGB(rgb255 [3]float64) [3]float64 {
	return [3]float64{rgb255[0] / 255, rgb255[1] / 255, rgb255[2] / 255}
}
