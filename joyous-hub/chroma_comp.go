package main

import (
	"image"
	"image/color"
	"math"
	"sync"
)

// Per-panel chroma compensation. A panel's inks reproduce some hues almost
// fully and lose a lot of others: on the lounge, orange and yellow keep about
// 95% of their chroma, red 72%, green 65%, blue 61%, magenta 47% (23 photos,
// rendered vs source at viewing distance). A flat boost (the old 1.3x chroma
// boost) oversaturates the hues that were already right; this boosts each hue
// by what the panel loses there.
//
// The loss is measured per palette by rendering a chart of hue x chroma x
// lightness patches (with black and white bars, so the dynamic-range fit
// behaves as it does on a photo) through the normal pipeline, without
// compensation, and comparing each patch's rendered chroma at viewing
// distance with its source chroma. Gains measured this way matched gains
// measured on the 23 photos (lounge Δab 7.74 -> 7.30 vs 7.29; 28.5" 7.15 ->
// 6.98 vs 6.99; hue error 17.8° -> 15.1°).
const (
	chromaGainHues = 24  // one gain per 15° of source hue
	chromaGainMax  = 1.6 // cap: beyond this a hue is out of reach anyway
	chromaChartPx  = 40  // chart patch size
)

var (
	chromaChartC = []float64{12, 22, 32, 45}
	chromaChartL = []float64{35, 50, 65, 80}
)

type chromaGains [chromaGainHues]float64

// at interpolates the gain for a LAB colour's hue.
func (g *chromaGains) at(lab [3]float64) float64 {
	h := math.Atan2(lab[2], lab[1]) * 180 / math.Pi
	if h < 0 {
		h += 360
	}
	f := h / (360.0 / chromaGainHues)
	i := int(f) % chromaGainHues
	t := f - math.Floor(f)
	return g[i]*(1-t) + g[(i+1)%chromaGainHues]*t
}

var chromaGainsCache sync.Map // [8][3]float64 palette -> *chromaGains

// chromaGainsFor returns the (cached) per-hue gains for a palette of up to 8
// inks.
func chromaGainsFor(pal [][3]float64, linear bool) *chromaGains {
	var key [9][3]float64
	copy(key[:], pal)
	if linear {
		key[8][0] = 1
	}
	if v, ok := chromaGainsCache.Load(key); ok {
		return v.(*chromaGains)
	}
	v, _ := chromaGainsCache.LoadOrStore(key, measureChromaGains(pal, linear))
	return v.(*chromaGains)
}

// measureChromaGains: with linear (TEMP A/B "[linear]") the chart is
// dithered in linear light and viewed as the eye sees side-by-side dots,
// blurred in linear light.
func measureChromaGains(pal [][3]float64, linear bool) *chromaGains {
	const ps = chromaChartPx
	rows := len(chromaChartC) * len(chromaChartL)
	w, h := chromaGainHues*ps, (rows+2)*ps
	chart := image.NewRGBA(image.Rect(0, 0, w, h))
	type patch struct {
		x, y, hue int
		src       [3]float64
	}
	var patches []patch
	fill := func(x0, y0, x1, y1 int, c color.RGBA) {
		for y := y0; y < y1; y++ {
			for x := x0; x < x1; x++ {
				chart.SetRGBA(x, y, c)
			}
		}
	}
	for hi := range chromaGainHues {
		hue := float64(hi) * 360 / chromaGainHues * math.Pi / 180
		for ci, c := range chromaChartC {
			for li, l := range chromaChartL {
				rgb := labToSRGB([3]float64{l, c * math.Cos(hue), c * math.Sin(hue)})
				row := ci*len(chromaChartL) + li
				fill(hi*ps, row*ps, (hi+1)*ps, (row+1)*ps,
					color.RGBA{uint8(rgb[0]*255 + .5), uint8(rgb[1]*255 + .5), uint8(rgb[2]*255 + .5), 255})
				patches = append(patches, patch{hi*ps + ps/2, row*ps + ps/2, hi, srgbToLAB(rgb)})
			}
		}
	}
	fill(0, rows*ps, w, (rows+1)*ps, color.RGBA{0, 0, 0, 255})
	fill(0, (rows+1)*ps, w, h, color.RGBA{255, 255, 255, 255})

	pipe := standardColorPipeline()
	pipe.ChromaCompensation = false
	pipe.AutoWhiteBalance = false
	pipe.TempLinear = linear
	out := RenderIndicesToRGB(StuckiTwoPalette(chart, pal, pipe, false, stuckiOptionsPhoto(pipe)), pal)
	seen := blurredLab(out, 4) // viewing distance
	if linear {
		seen = blurredLabLinear(out, 4)
	}

	var kept, n [chromaGainHues]float64
	for _, p := range patches {
		cs := math.Hypot(p.src[1], p.src[2])
		if cs < 5 {
			continue
		}
		// Both from true neutral: the eye doesn't adapt to the panel's grey
		// (colour photos aren't shifted onto it).
		o := seen[p.y*w+p.x]
		kept[p.hue] += math.Hypot(o[1], o[2]) / cs
		n[p.hue]++
	}
	gains := &chromaGains{}
	for i := range gains {
		gains[i] = 1
		if kept[i] > 0 {
			gains[i] = min(chromaGainMax, max(1, n[i]/kept[i]))
		}
	}
	return gains
}

// blurredLab is img's LAB after a Gaussian blur of the sRGB channels.
func blurredLab(img image.Image, sigma float64) [][3]float64 {
	rgba := asRGBA(img)
	b := rgba.Bounds()
	w, h := b.Dx(), b.Dy()
	var pl [3][]float32
	for c := range pl {
		pl[c] = make([]float32, w*h)
	}
	for y := range h {
		row := rgba.Pix[rgba.PixOffset(b.Min.X, b.Min.Y+y):]
		for x := range w {
			for c := range 3 {
				pl[c][y*w+x] = float32(row[4*x+c])
			}
		}
	}
	for c := range pl {
		pl[c] = gaussianBlurPlane(pl[c], w, h, sigma)
	}
	out := make([][3]float64, w*h)
	for i := range out {
		out[i] = srgbToLAB([3]float64{float64(pl[0][i]) / 255, float64(pl[1][i]) / 255, float64(pl[2][i]) / 255})
	}
	return out
}

// blurredLabLinear is img's LAB after a Gaussian blur in linear light: how
// side-by-side dots average at viewing distance.
func blurredLabLinear(img image.Image, sigma float64) [][3]float64 {
	rgba := asRGBA(img)
	b := rgba.Bounds()
	w, h := b.Dx(), b.Dy()
	var pl [3][]float32
	for c := range pl {
		pl[c] = make([]float32, w*h)
	}
	for y := range h {
		row := rgba.Pix[rgba.PixOffset(b.Min.X, b.Min.Y+y):]
		for x := range w {
			for c := range 3 {
				pl[c][y*w+x] = float32(lin255(float64(row[4*x+c])) / 255)
			}
		}
	}
	for c := range pl {
		pl[c] = gaussianBlurPlane(pl[c], w, h, sigma)
	}
	out := make([][3]float64, w*h)
	for i := range out {
		out[i] = linearRGBToLab([3]float64{float64(pl[0][i]), float64(pl[1][i]), float64(pl[2][i])})
	}
	return out
}
