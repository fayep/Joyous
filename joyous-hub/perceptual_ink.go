package main

import "sync"

// Perceptual ink choice. The dither picks each pixel's ink (and the second
// candidate for threshold modulation) by CIELAB distance rather than RGB
// distance; the error it diffuses stays in RGB. In RGB a dusky pink lipstick
// is nearer the 28.5"'s brown ink than its red, so lips were drawn in brown
// and white dots and came out paler than the skin; by eye the red is nearer.
// On 23 photos (with capped chroma compensation) colour error fell from 8.14
// to 6.83 Δab on the lounge and 7.56 to 5.91 on the 28.5", hue error 20° ->
// 16° and 18° -> 13°.
//
// The pixel's LAB comes from a 64-level-per-channel table (error under about
// 1 ΔE), so the serial scan pays a lookup instead of three powers.
const inkLabLevels = 64

var (
	inkLabOnce sync.Once
	inkLabLUT  [][3]float32
)

func buildInkLabLUT() {
	const n = inkLabLevels
	inkLabLUT = make([][3]float32, n*n*n)
	parallelRows(n, func(r0, r1 int) {
		for r := r0; r < r1; r++ {
			for g := range n {
				for b := range n {
					lab := srgbToLAB([3]float64{float64(r) / (n - 1), float64(g) / (n - 1), float64(b) / (n - 1)})
					inkLabLUT[(r*n+g)*n+b] = [3]float32{float32(lab[0]), float32(lab[1]), float32(lab[2])}
				}
			}
		}
	})
}

// pickLab is the LAB of an RGB dither value (0-255, may overshoot), clamped
// and quantised to the table.
func pickLab(rgb [3]float64) [3]float64 {
	inkLabOnce.Do(buildInkLabLUT)
	var q [3]int
	for k, v := range rgb {
		i := int(v*(inkLabLevels-1)/255 + 0.5)
		q[k] = max(0, min(inkLabLevels-1, i))
	}
	l := inkLabLUT[(q[0]*inkLabLevels+q[1])*inkLabLevels+q[2]]
	return [3]float64{float64(l[0]), float64(l[1]), float64(l[2])}
}

// paletteLab is each ink's LAB.
func paletteLab(pal [][3]float64) [][3]float64 {
	out := make([][3]float64, len(pal))
	for i, p := range pal {
		out[i] = srgbToLAB(unitRGB(p))
	}
	return out
}
