package main

import (
	"math"
	"sync"
)

// Automatic white balance for photos with a cool colour cast: a camera white
// balance left in shade or under an overcast sky. On a monitor the eye adapts
// to a mild cast; on a panel with a bluish black ink and no magenta, a blue
// cast turns greys and whites blue and skin sallow (Mum & Dad @ Winery: white
// paint at b* -12, faces at hue -40°, which the lounge can only render grey).
//
// The cast is estimated from a white patch, the brightest near-neutral pixels,
// and removed with a von Kries scaling of linear RGB that keeps luminance.
// Rules, from a pass over the whole library (205 photos):
//   - Warm casts are left alone. Sunsets, golden hour and tungsten interiors
//     are the light the photo is about; correcting them drained Barnstaple
//     Long Bridge, Symonds Yat and Instow Sand Dunes.
//   - The patch must be bright (real whites). In dark photos the "brightest
//     neutral" is a mid-tone and the estimate is meaningless.
//   - The top of the frame is ignored, so sky and clouds (naturally bluish)
//     are not taken as white: a low-sun portrait under blue sky turned
//     lavender.
//
// With these rules 58 of 205 photos are corrected, 25 of them by more than
// 2.5 ΔE (the Winery and Beltane set, Alcatraz, snow scenes).
const (
	wbPatchMaxC   = 20.0 // near-neutral candidates: C* below this
	wbPatchTop    = 0.98 // the patch is the brightest 2% of candidates
	wbPatchMinL   = 80.0 // and must be at least this bright
	wbSkipTopFrac = 0.30 // rows in the top 30% (sky) are not candidates
	wbStrength    = 0.9  // fraction of the cast removed (as von Kries exponent)
)

// whiteBalanceGains returns linear-RGB gains that neutralise a cool white
// patch, normalised to keep a grey's luminance; ok is false when the photo
// should be left alone.
func whiteBalanceGains(li *labImage) (g [3]float64, ok bool) {
	g = [3]float64{1, 1, 1}
	w, h := li.rect.Dx(), li.rect.Dy()
	y0 := int(wbSkipTopFrac * float64(h))
	if h-y0 <= 0 {
		return g, false
	}
	// Pass 1: histogram of candidates' L* (0.1 steps), rows in parallel.
	const bins = 1001
	var mu sync.Mutex
	var hist [bins]int
	total := 0
	parallelRows(h-y0, func(r0, r1 int) {
		var local [bins]int
		n := 0
		for _, p := range li.lab[(y0+r0)*w : (y0+r1)*w] {
			if math.Hypot(p[1], p[2]) < wbPatchMaxC {
				local[max(0, min(bins-1, int(p[0]*10)))]++
				n++
			}
		}
		mu.Lock()
		for i, c := range local {
			hist[i] += c
		}
		total += n
		mu.Unlock()
	})
	if total < 100 {
		return g, false
	}
	// The brightest (1 - wbPatchTop) of candidates.
	want := int((1 - wbPatchTop) * float64(total))
	bin := bins - 1
	for seen := hist[bin]; seen < want && bin > 0; seen += hist[bin] {
		bin--
	}
	thr := float64(bin) / 10
	if thr < wbPatchMinL {
		return g, false
	}
	// Pass 2: mean linear RGB and b* of the patch.
	var sum [3]float64
	var sumB, n float64
	parallelRows(h-y0, func(r0, r1 int) {
		var ls [3]float64
		var lb, ln float64
		for _, p := range li.lab[(y0+r0)*w : (y0+r1)*w] {
			if p[0] < thr || math.Hypot(p[1], p[2]) >= wbPatchMaxC {
				continue
			}
			c := labToLinearRGB(p)
			for k := range 3 {
				ls[k] += c[k]
			}
			lb += p[2]
			ln++
		}
		mu.Lock()
		for k := range 3 {
			sum[k] += ls[k]
		}
		sumB += lb
		n += ln
		mu.Unlock()
	})
	if n == 0 || sumB/n >= 0 {
		return g, false // warm or neutral white
	}
	e := [3]float64{sum[0] / n, sum[1] / n, sum[2] / n}
	lum := 0.2126*e[0] + 0.7152*e[1] + 0.0722*e[2]
	if lum <= 0 || e[0] <= 0 || e[1] <= 0 || e[2] <= 0 {
		return g, false
	}
	for k := range 3 {
		g[k] = math.Pow(lum/e[k], wbStrength)
	}
	norm := 0.2126*g[0] + 0.7152*g[1] + 0.0722*g[2]
	for k := range 3 {
		g[k] /= norm
	}
	return g, true
}

// applyWhiteBalance scales every pixel's linear RGB by g.
func applyWhiteBalance(li *labImage, g [3]float64) *labImage {
	return li.mapped(func(_, _ int, p *[3]float64) bool {
		c := labToLinearRGB(*p)
		for k := range 3 {
			c[k] *= g[k]
		}
		*p = linearRGBToLab(c)
		return true
	})
}

// labToLinearRGB converts LAB to linear sRGB, unclipped.
func labToLinearRGB(lab [3]float64) [3]float64 {
	fy := (lab[0] + 16) / 116
	fx := fy + lab[1]/500
	fz := fy - lab[2]/200
	inv := func(f float64) float64 {
		if f > 0.206897 {
			return f * f * f
		}
		return (f - 16.0/116) / 7.787
	}
	xyz := [3]float64{inv(fx) * xyzD65[0], inv(fy) * xyzD65[1], inv(fz) * xyzD65[2]}
	var c [3]float64
	for r := range 3 {
		for j := range 3 {
			c[r] += xyzToRGB[r][j] * xyz[j]
		}
	}
	return c
}

// linearRGBToLab converts linear sRGB (unclipped) to LAB.
func linearRGBToLab(c [3]float64) [3]float64 {
	var f [3]float64
	for r := range 3 {
		v := 0.0
		for j := range 3 {
			v += rgbToXYZ[r][j] * c[j]
		}
		if t := v / xyzD65[r]; t > 0.008856 {
			f[r] = math.Cbrt(t)
		} else {
			f[r] = 7.787*t + 16.0/116
		}
	}
	return [3]float64{116*f[1] - 16, 500 * (f[0] - f[1]), 200 * (f[1] - f[2])}
}
