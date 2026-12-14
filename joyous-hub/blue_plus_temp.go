package main

import "math"

// TEMP A/B ("[blue+]"): model the blue ink (index 4) with twice its measured
// chroma at the same L*, as if it is stronger than its meter reading, so the
// dither uses about half as much of it. Clamped to sRGB.
func bluePlusPalette(pal [][3]float64) [][3]float64 {
	out := append([][3]float64(nil), pal...)
	lab := srgbToLAB(unitRGB(pal[4]))
	lab[1] *= 2
	lab[2] *= 2
	rgb := labTo255(lab)
	for k := range rgb {
		rgb[k] = math.Round(math.Max(0, math.Min(255, rgb[k])))
	}
	out[4] = rgb
	return out
}
