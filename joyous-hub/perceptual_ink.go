package main

import "sync"

// Perceptual ink choice. Among the perceptualCandidates inks nearest in RGB,
// the dither picks each pixel's ink (and the second candidate for threshold
// modulation) by CIELAB distance; the error it diffuses stays in RGB (linear
// light).
//
// In RGB a dusky pink lipstick is nearer the 28.5"'s brown ink than its red,
// so lips were drawn in brown and white dots and came out paler than the
// skin; by eye the red is nearer, and it is among the three RGB-nearest.
// Choosing by LAB among all inks went too far: light skin with a violet cast
// (Dad in Mum & Dad @ Winery) matched the dark blue ink best on average and
// a third of his face became blue dots. Limiting the choice to the RGB-nearest
// three keeps dark inks out of light areas (blue ink in his face 33% -> 3%).
//
// On 23 photos, against RGB choice: lounge Δab 8.14 -> 6.51, hue error
// 20.3° -> 15.3°; 28.5" 7.56 -> 6.25, 18.0° -> 15.2°. Lips render ~8 L*
// darker than the foundation on both panels (was 3.5-4).
//
// The pixel's LAB comes from a 64-level-per-channel table (error under about
// 1 ΔE), so the serial scan pays a lookup instead of three powers.
const inkLabLevels = 64

// perceptualCandidates is how many RGB-nearest inks LAB chooses among.
const perceptualCandidates = 3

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

// rgbNearestSet returns a bit set of the k inks nearest rgb in RGB.
func rgbNearestSet(rgb [3]float64, pal [][3]float64, k int) uint8 {
	var d [8]float64
	for i, c := range pal {
		dr, dg, db := rgb[0]-c[0], rgb[1]-c[1], rgb[2]-c[2]
		d[i] = dr*dr + dg*dg + db*db
	}
	var set uint8
	for range min(k, len(pal)) {
		best := -1
		for i := range pal {
			if set&(1<<i) == 0 && (best < 0 || d[i] < d[best]) {
				best = i
			}
		}
		set |= 1 << best
	}
	return set
}
