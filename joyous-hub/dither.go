package main

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"math"
	"runtime"
	"sync"
	"sync/atomic"
)

// PaletteInkJoy holds legacy physical ink RGB (use PaletteInkJoyDisplay for dither).
var PaletteInkJoy = [6][3]float64{
	{30, 30, 30},
	{149, 162, 165},
	{166, 165, 17},
	{121, 23, 17},
	{0, 76, 136},
	{46, 91, 65},
}

// PaletteInkJoySend (P1) — pure sRGB primaries (verify on frame).
var PaletteInkJoySend = [6][3]float64{
	{0, 0, 0},
	{255, 255, 255},
	{255, 255, 0},
	{255, 0, 0},
	{0, 0, 255},
	{0, 255, 0},
}

// PaletteInkJoyDisplay (P2) — on-panel Stucki targets (IMG_0158 primaries, click calibration).
var PaletteInkJoyDisplay = [6][3]float64{
	{42, 33, 38},
	{206, 218, 213},
	{213, 206, 84},
	{115, 36, 26},
	{47, 98, 176},
	{97, 134, 113},
}

// PaletteSamsungSend (P1) — pure sRGB primaries written to PNG.
var PaletteSamsungSend = [6][3]float64{
	{0, 0, 0},       // #000000 black
	{255, 255, 255}, // #FFFFFF white
	{255, 255, 0},   // #FFFF00 yellow
	{255, 0, 0},     // #FF0000 red
	{0, 0, 255},     // #0000FF blue
	{0, 255, 0},     // #00FF00 green
}

// PaletteSamsungDisplay (P2) — on-panel Stucki targets (IMG_0111 primaries, right sample).
var PaletteSamsungDisplay = [6][3]float64{
	{35, 35, 45},
	{176, 186, 195},
	{195, 183, 12},
	{121, 6, 0},
	{0, 74, 159},
	{50, 105, 98},
}

// PaletteSamsung is the send palette (alias kept for callers that only need P1).
var PaletteSamsung = PaletteSamsungSend

const samsungW, samsungH = 2560, 1440

// stuckiPreDitherNoise breaks up visible banding in smooth gradients (sky, water)
// before error diffusion. Deterministic per pixel so output is stable for caching.
const stuckiPreDitherNoise = 3.0

// stuckiEdgePreserve limits how much quantization error crosses strong luminance
// edges (lightning vs cloud). Kept moderate — high values posterize soft face
// gradients into peach/teal islands with sharp borders.
const stuckiEdgePreserve = 0.40

// stuckiThresholdModStrength is Zhou–Fang threshold amplitude in percent-of-span
// units (12 → ±0.24 around 0.5 at full midtone weight).
const stuckiThresholdModStrength = 12.0

// stuckiPeachThresholdExtra adds extra threshold jitter on skin so peach
// midtones mix at a finer spatial scale instead of locking into large
// same-mix regions with harsh boundaries between them.
const stuckiPeachThresholdExtra = 0.28

// renderVersion stamps the hub's render cache (10", 13" and 28.5" renders).
// Bump it in any change that alters rendered output: dither, palettes,
// sharpening, scaling, tone mapping. Startup clears the cache when the stamp
// differs. Don't bump it for changes that leave renders identical, so a plain
// release keeps its cache.
//
//	2: colour edge-enhanced error diffusion (ColorDetail, ColorEdges)
//	3: ColorDetail/ColorEdges measured before colour processing (sky seam)
//	4: no PeachFloyd blend or anti-run on skin (stuckiOptionsPhoto)
//	5: people photos detected by Apple Vision faces (peopleDetectVersion 3)
//	6: highlight roll-off (soft gamut compression near panel white)
//	7: no green-ink ban on skin
//	8: gap-free gamut LUT; hue-preserving skin compression in people photos
//	9: one float LAB buffer through the pipeline (no 8-bit rounding between stages)
//	10: LAB -> sRGB rounds to nearest instead of truncating (floatTo8)
//	11: 28.5" luminance transition from blurred L*, 16 levels (smaller files)
//	12: parallel Catmull-Rom resize (within 1 level of x/image/draw's)
//	13: photos scanned left to right on every row (no serpentine), in parallel
//	14: per-panel per-hue chroma compensation; automatic white balance of cool
//	    casts; the per-image chroma boost is now 1.15x on top; colour photos
//	    no longer adapted to the panel's grey axis; black-and-white photos
//	    detected and rendered in black and white ink
//	15: error diffusion, gamut map and ink quadruples in linear light (dots
//	    mix as light, not as gamma-encoded values); closest reachable colour
//	    by Oklab distance replaces gamut compression; no 2x2 mix affinity;
//	    images drawn only in the panel's inks pass through undithered
//	16: each pixel's four inks from the tetrahedron containing its own colour,
//	    not the nearest lookup-grid node's (crackle on smooth skin)
//	17: photos' dots swapped towards the photo's fine detail (swapForDetail)
//	18: a swap only where it brings the panel closer to the photo as the eye
//	    sees it (no dashes along faint texture)
//	19: sharpening's knee 5 -> 10 L*
//	24: warm interiors with people adapted to their own white (warm_white.go);
//	    20-23 were gamut-map trials on m1ni, never merged
//	25: no crop saved: the whole photo with bars in the frame's colour
//	    (crop_pad.go), not a centre crop or a stretch
const renderVersion = 25

// stuckiColorDetail is the production ColorDetail gain; stuckiColorDetailSigma
// is the Gaussian sigma (px) of the local mean it measures detail against.
const (
	stuckiColorDetail      = 1.2
	stuckiColorDetailSigma = 1.2
)

const (
	stuckiEdgeSoft = 6.0  // below: full error diffusion (face soft gradients live here)
	stuckiEdgeHard = 28.0 // above: minimum transfer across the edge
)

// stuckiOptions selects error-diffusion tuning for StuckiTwoPalette.
type stuckiOptions struct {
	Serpentine   bool
	EdgePreserve float64
	PreDither    bool
	DynamicRange bool
	ThresholdMod float64 // 0 = off; else Zhou–Fang midtone threshold jitter
	// PerceptualInk picks inks by LAB distance (perceptual_ink.go).
	PerceptualInk bool
	// ColorDetail (0 = off) is colour edge-enhanced error diffusion: the ink
	// is chosen for value + ColorDetail*(pixel - local mean), so a leaf that is
	// yellower or darker than its surroundings leans to the contrasting ink,
	// while the diffused error still uses the unboosted value (mean tone and
	// colour balance are unchanged).
	ColorDetail float64
	// ColorEdges makes EdgePreserve measure colour distance between pixels
	// rather than luminance only, so hue edges (yellow leaf on brown) stop
	// leaking error across them too.
	ColorEdges bool
	// detailSrc is the image ColorDetail measures detail on and ColorEdges
	// measures colour differences on: the photo before tone/colour processing
	// and pre-dither noise, so neither pipeline-made colour steps nor the
	// noise count as detail or hue edges. (ColorEdges' luminance step still
	// comes from the processed, noisy image, as before ColorEdges existed;
	// the noise there is ±3, well under stuckiEdgeSoft.)
	detailSrc image.Image
}

// stuckiOptionsSamsung is the production photo dither (see stuckiOptionsPhoto).
func stuckiOptionsSamsung(pipe ColorPipeline) stuckiOptions {
	return stuckiOptionsPhoto(pipe)
}

// stuckiOptionsInkJoy matches Samsung (also used by the reMarkable).
func stuckiOptionsInkJoy(pipe ColorPipeline) stuckiOptions {
	return stuckiOptionsPhoto(pipe)
}

// stuckiOptionsPhoto: Stucki with colour detail and colour edges everywhere,
// skin included. Since ColorDetail (Dec 2026) the skin-specific dither
// workarounds stopped earning their keep and were removed: measured on five
// faces with the lounge palette, the Floyd–Steinberg blend on skin gave no
// smoother skin and blurred features; the anti-run nudge laid a regular
// cross-hatch on smooth light skin (lattice energy 0.071 vs 0.041); and with
// runs gone, the green-ink ban made no difference to colour error.
//
// No serpentine: with blue-noise threshold jitter the left-to-right raster
// scan shows no directional texture (sky ink-pair symmetry between the two
// diagonals within 0.8% either way on Sutro, lounge and 28.5"), and a raster
// scan runs as a parallel wavefront (stuckiScanWavefront).
func stuckiOptionsPhoto(pipe ColorPipeline) stuckiOptions {
	return stuckiOptions{
		EdgePreserve:  stuckiEdgePreserve,
		PreDither:     true,
		DynamicRange:  pipe.LABDynamicRangeEnabled,
		ThresholdMod:  stuckiThresholdModStrength,
		ColorDetail:   stuckiColorDetail,
		ColorEdges:    true,
		PerceptualInk: true,
	}
}

// hiBytes maps palette index 0-5 to the hi byte values used in the .bin format.
var hiBytes = [6]byte{0x01, 0x02, 0x03, 0x04, 0x06, 0x07}
var hiByteToIdx = map[byte]int{0x01: 0, 0x02: 1, 0x03: 2, 0x04: 3, 0x06: 4, 0x07: 5}

// NativeEncode encodes hi and lo grids (top-to-bottom) as a native paletted PNG.
// Palette index = hiIndex * 32 + lo/8; palette RGB = (hiByte, loVal, 0).
func NativeEncode(hi, lo [][]byte) image.Image {
	h := len(hi)
	if h == 0 {
		return image.NewPaletted(image.Rect(0, 0, 0, 0), nativePalette())
	}
	w := len(hi[0])
	pal := nativePalette()
	img := image.NewPaletted(image.Rect(0, 0, w, h), pal)
	for y := range h {
		for x := range w {
			hiIdx := hiByteToIdx[hi[y][x]]
			loStep := int(lo[y][x]) / 8
			img.SetColorIndex(x, y, uint8(hiIdx*32+loStep))
		}
	}
	return img
}

// NativeDecode decodes a native paletted PNG back to hi/lo grids (top-to-bottom).
func NativeDecode(img image.Image) (hi, lo [][]byte) {
	b := img.Bounds()
	h, w := b.Dy(), b.Dx()
	hi = make([][]byte, h)
	lo = make([][]byte, h)
	pal, ok := img.(*image.Paletted)
	if !ok {
		// Convert to paletted via palette
		for y := range h {
			hi[y] = make([]byte, w)
			lo[y] = make([]byte, w)
		}
		return
	}
	palette := pal.Palette
	for y := range h {
		hi[y] = make([]byte, w)
		lo[y] = make([]byte, w)
		for x := range w {
			idx := pal.ColorIndexAt(x, y)
			if int(idx) < len(palette) {
				r, g, _, _ := palette[idx].RGBA()
				hi[y][x] = byte(r >> 8) // R channel = hi byte value
				lo[y][x] = byte(g >> 8) // G channel = lo byte value
			}
		}
	}
	return
}

// ToBin interleaves hi/lo grids into a raw .bin byte slice (bottom-to-top row order).
// rotate90CCW rotates an image 90° counter-clockwise.
// Input w×h → output h×w.
func rotate90CCW(src image.Image) image.Image {
	if p, ok := src.(*paddedImage); ok {
		// (x, y) -> (y, w-1-x): the photo's rect turns with it.
		w := p.Bounds().Dx()
		c := p.content
		return &paddedImage{RGBA: asRGBA(rotate90CCW(p.RGBA)), content: image.Rect(c.Min.Y, w-c.Max.X, c.Max.Y, w-c.Min.X)}
	}
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	dst := image.NewRGBA(image.Rect(0, 0, h, w))
	for y := range h {
		for x := range w {
			// 90° CCW: dst(y, w-1-x) = src(x, y)
			dst.Set(y, w-1-x, src.At(b.Min.X+x, b.Min.Y+y))
		}
	}
	return dst
}

func ToBin(hi, lo [][]byte) []byte {
	h := len(hi)
	if h == 0 {
		return []byte{}
	}
	w := len(hi[0])
	out := make([]byte, w*h*2)
	i := 0
	for row := h - 1; row >= 0; row-- { // bottom-to-top
		for x := range w {
			out[i] = hi[row][x]
			out[i+1] = lo[row][x]
			i += 2
		}
	}
	return out
}

// FromBin splits a raw .bin byte slice into hi/lo grids (top-to-bottom, display order).
func FromBin(bin []byte, w, h int) (hi, lo [][]byte) {
	hi = make([][]byte, h)
	lo = make([][]byte, h)
	for y := range h {
		hi[y] = make([]byte, w)
		lo[y] = make([]byte, w)
	}
	// Bin is bottom-to-top; iterate in reverse to fill display-order (top-to-bottom).
	i := 0
	for row := h - 1; row >= 0; row-- {
		for x := range w {
			hi[row][x] = bin[i]
			lo[row][x] = bin[i+1]
			i += 2
		}
	}
	return
}

// wipeStepAt maps a 0..1 position along an axis to lo bytes 0,8,…,248 (31 steps).
func wipeStepAt(pos float64) byte {
	if pos < 0 {
		pos = 0
	}
	if pos > 1 {
		pos = 1
	}
	step := int(pos*30 + 0.5)
	if step > 30 {
		step = 30
	}
	if step == 30 {
		return 248
	}
	return byte(step * 8)
}

const wipeStepCount = 31

// wipeStepIndexToByte maps step index 0..30 to lo bytes 0,8,…,248.
func wipeStepIndexToByte(i int) byte {
	i %= wipeStepCount
	if i < 0 {
		i += wipeStepCount
	}
	if i >= wipeStepCount-1 {
		return 248
	}
	return byte(i * 8)
}

// wipeStepIndexFromByte returns the step index for a lo byte.
func wipeStepIndexFromByte(lo byte) int {
	if lo >= 248 {
		return wipeStepCount - 1
	}
	return int(lo / 8)
}

// MakeHorizontalLineWipe assigns one lo step per row (constant across width).
// stride must be coprime with wipeStepCount so rows 0..30 cycle all 31 steps;
// adjacent rows land on non-consecutive step indices (stride 14 for 31 steps).
func MakeHorizontalLineWipe(w, h, stride int) [][]byte {
	if stride <= 0 {
		stride = 14
	}
	grid := make([][]byte, h)
	for y := range h {
		idx := (y % wipeStepCount) * stride % wipeStepCount
		lo := wipeStepIndexToByte(idx)
		grid[y] = make([]byte, w)
		for x := range w {
			grid[y][x] = lo
		}
	}
	return grid
}

// MakeVerticalSweepWipe generates a left-to-right curtain: each column shares one lo
// step (vertical band), earliest at x=0 and latest at x=w-1.
func MakeVerticalSweepWipe(w, h int) [][]byte {
	grid := make([][]byte, h)
	denom := float64(w - 1)
	if w <= 1 {
		denom = 1
	}
	for y := range h {
		grid[y] = make([]byte, w)
		for x := range w {
			grid[y][x] = wipeStepAt(float64(x) / denom)
		}
	}
	return grid
}

// MakeLoLadderWipe maps a cols×rows grid of lo octets (0–7, 8–15, …, 248–255) with
// bandsPerCell horizontal bands stepping lo by 1 top-to-bottom inside each block.
// Default 4×8×8 tiles the full byte range 0…255.
func MakeLoLadderWipe(w, h, cols, rows, bandsPerCell int) [][]byte {
	if cols < 1 {
		cols = 4
	}
	if rows < 1 {
		rows = 8
	}
	if bandsPerCell < 1 {
		bandsPerCell = 8
	}
	cellW := w / cols
	cellH := h / rows
	if cellW < 1 {
		cellW = 1
	}
	if cellH < 1 {
		cellH = 1
	}
	grid := make([][]byte, h)
	for y := range h {
		grid[y] = make([]byte, w)
		row := y / cellH
		if row >= rows {
			row = rows - 1
		}
		band := y % cellH * bandsPerCell / cellH
		if band >= bandsPerCell {
			band = bandsPerCell - 1
		}
		for x := range w {
			col := x / cellW
			if col >= cols {
				col = cols - 1
			}
			idx := row*cols + col
			v := idx*bandsPerCell + band
			if v > 255 {
				v = 255
			}
			grid[y][x] = byte(v)
		}
	}
	return grid
}

// buildLoLadderPrimariesGrids fills a black field (hi=black, lo=248) with a cols×rows
// lattice. Each cell has bandsPerCell lo bands vertically and primaryCols ink columns
// horizontally (six primaries by default).
func buildLoLadderPrimariesGrids(w, h, cols, rows, bandsPerCell, primaryCols int) (hi, lo [][]byte) {
	if cols < 1 {
		cols = 4
	}
	if rows < 1 {
		rows = 8
	}
	if bandsPerCell < 1 {
		bandsPerCell = 8
	}
	if primaryCols < 1 {
		primaryCols = 6
	}
	const marginX, marginY = 48, 48
	gridW := w - 2*marginX
	gridH := h - 2*marginY
	if gridW < cols {
		gridW = w
	}
	if gridH < rows {
		gridH = h
	}
	cellW := gridW / cols
	cellH := gridH / rows
	if cellW < 1 {
		cellW = 1
	}
	if cellH < 1 {
		cellH = 1
	}
	hi = make([][]byte, h)
	lo = make([][]byte, h)
	for y := range h {
		hi[y] = make([]byte, w)
		lo[y] = make([]byte, w)
		for x := range w {
			hi[y][x] = hiBytes[0]
			lo[y][x] = 248
		}
	}
	for y := range h {
		for x := range w {
			mx, my := marginX, marginY
			if gridW == w {
				mx = 0
			}
			if gridH == h {
				my = 0
			}
			if x < mx || x >= mx+gridW || y < my || y >= my+gridH {
				continue
			}
			gx := x - mx
			gy := y - my
			col := gx / cellW
			row := gy / cellH
			if col >= cols || row >= rows {
				continue
			}
			cellX0 := col * cellW
			cellY0 := row * cellH
			localX := gx - cellX0
			localY := gy - cellY0
			band := localY * bandsPerCell / cellH
			if band >= bandsPerCell {
				band = bandsPerCell - 1
			}
			primary := localX * primaryCols / cellW
			if primary >= primaryCols {
				primary = primaryCols - 1
			}
			idx := row*cols + col
			v := idx*bandsPerCell + band
			if v > 255 {
				v = 255
			}
			hi[y][x] = hiBytes[primary]
			lo[y][x] = byte(v)
		}
	}
	return hi, lo
}

// BuildBlackUniform248Bin is a full-frame black image at terminal lo=248.
func BuildBlackUniform248Bin(w, h int) []byte {
	hi := make([][]byte, h)
	lo := make([][]byte, h)
	for y := range h {
		hi[y] = make([]byte, w)
		lo[y] = make([]byte, w)
		for x := range w {
			hi[y][x] = hiBytes[0]
			lo[y][x] = 248
		}
	}
	return ToBin(hi, lo)
}

// BuildLoLadderPrimariesBin is the InkJoy calibration .bin: black surround at lo=248
// with 8×4 cells of six primaries × lo 0…255.
func BuildLoLadderPrimariesBin(w, h int) []byte {
	hi, lo := buildLoLadderPrimariesGrids(w, h, 8, 4, 8, 6)
	return ToBin(hi, lo)
}

// MakeLuminanceLoWipe builds a topo-style lo grid from pre-DR L*.
// Bright regions start early (low lo); steep luminance ramps use more distinct lo steps.
func MakeLuminanceLoWipe(img image.Image) [][]byte {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	inLoL, inHiL := luminancePercentiles(img, 0.01, 0.99)
	if inHiL-inLoL < 0.5 {
		inHiL = inLoL + 0.5
	}

	lum := buildLABLGrid(img, w, h)
	grad := labGradientMagnitude(lum)
	flatG, steepG := labGradientPercentiles(grad, 0.20, 0.80)

	grid := make([][]byte, h)
	for y := 0; y < h; y++ {
		grid[y] = make([]byte, w)
		for x := 0; x < w; x++ {
			grid[y][x] = luminanceTopoLo(lum[y][x], grad[y][x], inLoL, inHiL, flatG, steepG)
		}
	}
	return grid
}

func buildLABLGrid(img image.Image, w, h int) [][]float64 {
	b := img.Bounds()
	lum := make([][]float64, h)
	for y := range h {
		lum[y] = make([]float64, w)
		for x := range w {
			lum[y][x] = pixelLABL(img.At(b.Min.X+x, b.Min.Y+y))
		}
	}
	return lum
}

func pixelLABL(c color.Color) float64 {
	r8, g8, b8, _ := c.RGBA()
	rgb := [3]float64{float64(r8>>8) / 255.0, float64(g8>>8) / 255.0, float64(b8>>8) / 255.0}
	return srgbToLAB(rgb)[0]
}

func labGradientMagnitude(lum [][]float64) [][]float64 {
	h, w := len(lum), len(lum[0])
	grad := make([][]float64, h)
	for y := 0; y < h; y++ {
		grad[y] = make([]float64, w)
		for x := 0; x < w; x++ {
			L := lum[y][x]
			var maxD float64
			if x > 0 {
				maxD = math.Max(maxD, math.Abs(L-lum[y][x-1]))
			}
			if x+1 < w {
				maxD = math.Max(maxD, math.Abs(L-lum[y][x+1]))
			}
			if y > 0 {
				maxD = math.Max(maxD, math.Abs(L-lum[y-1][x]))
			}
			if y+1 < h {
				maxD = math.Max(maxD, math.Abs(L-lum[y+1][x]))
			}
			grad[y][x] = maxD
		}
	}
	return grad
}

func labGradientPercentiles(grad [][]float64, loPct, hiPct float64) (flat, steep float64) {
	const bins = 501
	hist := make([]int, bins)
	total := 0
	maxG := 0.0
	for _, row := range grad {
		for _, g := range row {
			if g > maxG {
				maxG = g
			}
		}
	}
	if maxG <= 0 {
		return 0, 1
	}
	scale := float64(bins-1) / maxG
	for _, row := range grad {
		for _, g := range row {
			bin := int(g * scale)
			if bin < 0 {
				bin = 0
			} else if bin >= bins {
				bin = bins - 1
			}
			hist[bin]++
			total++
		}
	}
	if total == 0 {
		return 0, 1
	}
	loCount := int(float64(total) * loPct)
	hiCount := int(float64(total) * hiPct)
	if hiCount >= total {
		hiCount = total - 1
	}
	cum := 0
	loBin, hiBin := 0, bins-1
	loFound := false
	for i, c := range hist {
		cum += c
		if !loFound && cum > loCount {
			loBin = i
			loFound = true
		}
		if cum >= hiCount {
			hiBin = i
			break
		}
	}
	return float64(loBin) / scale, float64(hiBin) / scale
}

func luminanceTopoLo(L, grad, inLo, inHi, flatG, steepG float64) byte {
	if inHi <= inLo {
		return 124
	}
	t := 1 - clamp01((L-inLo)/(inHi-inLo))
	g := 0.0
	if steepG > flatG {
		g = clamp01((grad - flatG) / (steepG - flatG))
	} else {
		g = 1
	}

	nSteps := 1 + int(math.Round(g*255))
	var q float64
	if nSteps > 1 {
		q = math.Round(t*float64(nSteps-1)) / float64(nSteps-1)
	} else {
		q = t
	}
	return quantizeLoByte(int(math.Round(q * 255)))
}

func clamp01(t float64) float64 {
	if t < 0 {
		return 0
	}
	if t > 1 {
		return 1
	}
	return t
}

func quantizeLoByte(idx int) byte {
	if idx < 0 {
		idx = 0
	} else if idx > 255 {
		idx = 255
	}
	if idx >= 248 {
		return 248
	}
	coarse := (idx / 8) * 8
	fine := idx % 8
	return byte(coarse + fine)
}

// MakeUniformWipe sets the same lo step on every pixel (full-panel transition, no spatial pattern).
func MakeUniformWipe(w, h int, lo byte) [][]byte {
	grid := make([][]byte, h)
	row := make([]byte, w)
	for x := range w {
		row[x] = lo
	}
	for y := range h {
		grid[y] = append([]byte(nil), row...)
	}
	return grid
}

// MakeCheckerboardWipe alternates lo timing on a tile grid (even tiles loA, odd loB).
// offsetX/offsetY shift the lo phase (half-tile offset crosses the hi checkerboard).
func MakeCheckerboardWipe(w, h, tileW, tileH, offsetX, offsetY int, loA, loB byte) [][]byte {
	if tileW < 1 {
		tileW = 1
	}
	if tileH < 1 {
		tileH = 1
	}
	grid := make([][]byte, h)
	for y := range h {
		grid[y] = make([]byte, w)
		ty := (y + offsetY) / tileH
		for x := range w {
			tx := (x + offsetX) / tileW
			if (tx+ty)%2 == 0 {
				grid[y][x] = loA
			} else {
				grid[y][x] = loB
			}
		}
	}
	return grid
}

// MakeClockWipe generates the lo-byte clock wipe pattern for a w×h frame.
// Square clock wipe: pixels sweep outward from center clockwise, quantized to 31 steps (0,8,…,248).
func MakeClockWipe(w, h int) [][]byte {
	grid := make([][]byte, h)
	cy := float64(h-1) / 2.0
	cx := float64(w-1) / 2.0
	maxD := math.Sqrt(cy*cy + cx*cx)

	for y := range h {
		grid[y] = make([]byte, w)
		dy := float64(y) - cy
		for x := range w {
			dx := float64(x) - cx
			angle := math.Atan2(dx, -dy)
			if angle < 0 {
				angle += 2 * math.Pi
			}
			dist := math.Sqrt(dy*dy+dx*dx) / maxD
			order := math.Mod(angle/(2*math.Pi)+dist*0.01, 1.0)
			step := int(order * 31)
			if step >= 31 {
				step = 30
			}
			grid[y][x] = byte(step * 8)
		}
	}
	return grid
}

// moreColorsThan reports whether img has more than n distinct RGB colours,
// stopping as soon as it finds n+1: the pipeline only asks "is this a photo,
// not a flat graphic?" (n = 6), and counting every colour of a 3.7MP image
// in a map, up to four times per render, cost ~0.3s on m1ni.
func moreColorsThan(img image.Image, n int) bool {
	if li, ok := img.(*labImage); ok && n == 6 {
		return li.photo
	}
	seen := make(map[uint32]struct{}, n+1)
	b := img.Bounds()
	rgba, _ := img.(*image.RGBA)
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			var key uint32
			if rgba != nil {
				i := rgba.PixOffset(x, y)
				key = uint32(rgba.Pix[i])<<16 | uint32(rgba.Pix[i+1])<<8 | uint32(rgba.Pix[i+2])
			} else {
				r, g, bv, _ := img.At(x, y).RGBA()
				key = (r>>8)<<16 | (g>>8)<<8 | (bv >> 8)
			}
			seen[key] = struct{}{}
			if len(seen) > n {
				return true
			}
		}
	}
	return false
}

// StuckiDither applies Stucki error diffusion to img using the given palette.
// Returns a grid of palette indices (0-5).
// Kernel weights: A=8/42, B=4/42, C=2/42, D=1/42.
//
//	. . * A B
//	C B A B C
//	D C B C D
func StuckiDither(img image.Image, palette [][3]float64, opts stuckiOptions) [][]byte {
	src := asRGBA(img)
	b := src.Bounds()
	h, w := b.Dy(), b.Dx()

	buf := make([][]float64, h+4)
	for y := range h + 4 {
		buf[y] = make([]float64, (w+4)*3)
	}
	var lum [][]float64
	if opts.EdgePreserve > 0 {
		lum = make([][]float64, h)
	}
	// Load the error buffer and optional luminance from Pix, rows in parallel.
	parallelRows(h, func(y0, y1 int) {
		for y := y0; y < y1; y++ {
			row := src.Pix[src.PixOffset(b.Min.X, b.Min.Y+y):]
			if lum != nil {
				lum[y] = make([]float64, w)
			}
			for x := range w {
				i := x * 4
				r := float64(row[i])
				g := float64(row[i+1])
				bv := float64(row[i+2])
				base := (x + 2) * 3
				// The error is carried in linear light: side-by-side dots
				// average as light, not as gamma-encoded values.
				buf[y+2][base] = lin255(r)
				buf[y+2][base+1] = lin255(g)
				buf[y+2][base+2] = lin255(bv)
				if lum != nil {
					lum[y][x] = 0.2126*r + 0.7152*g + 0.0722*bv
				}
			}
		}
	})

	// The source pixel's LAB only feeds the peach weight and never changes
	// during the dither, so convert each pixel once up front (batched and in
	// parallel) rather than inside the serial error-diffusion loop.
	peachW := make([][]float64, h)
	labRowsParallel(src, func(y int, lab [][3]float64) {
		y -= b.Min.Y
		peachW[y] = make([]float64, w)
		for x := range w {
			peachW[y][x] = stuckiPeachWeightLAB(lab[x])
		}
	})

	var palLab [][3]float64
	var quads *inkQuads
	if opts.PerceptualInk {
		palLab = paletteLab(palette)
		if len(palette) >= 4 && len(palette) <= 8 {
			quads = inkQuadsFor(palette)
		}
	}

	// Detail and colour edges are measured on detailSrc (see stuckiOptions).
	var clean *image.RGBA
	if opts.ColorDetail > 0 || (opts.ColorEdges && lum != nil) {
		clean = src
		if ds := opts.detailSrc; ds != nil && ds.Bounds().Size() == b.Size() {
			clean = asRGBA(ds)
		}
	}
	var detail [][][3]float64
	if opts.ColorDetail > 0 {
		detail = colorDetailGrid(clean, stuckiColorDetailSigma)
	}
	var ec *stuckiEdgeCtx
	if lum != nil {
		ec = &stuckiEdgeCtx{lum: lum, preserve: opts.EdgePreserve, h: h, w: w}
		if opts.ColorEdges {
			ec.img = clean
		}
	}

	out := make([][]byte, h)
	for y := range h {
		out[y] = make([]byte, w)
	}
	// step dithers pixel (x, y) and spreads its error with the given taps
	// and per-pixel tap weights (nil: the plain kernel).
	errPal := linearPalette(palette)
	step := func(x, y int, taps *[stuckiTapCount]stuckiTap, wrow []float64) {
		by, bx := y+2, (x+2)*3
		pr := clamp255(buf[by][bx])
		pg := clamp255(buf[by][bx+1])
		pb := clamp255(buf[by][bx+2])
		// The ink is chosen on the encoded colour (the perceptual choice and
		// colour detail work in sRGB).
		pick := [3]float64{enc255(pr), enc255(pg), enc255(pb)}
		if detail != nil {
			k := opts.ColorDetail
			d := detail[y][x]
			pick = [3]float64{pick[0] + k*d[0], pick[1] + k*d[1], pick[2] + k*d[2]}
		}
		sp := src.Pix[src.PixOffset(b.Min.X+x, b.Min.Y+y):]
		srcPx := [3]float64{float64(sp[0]), float64(sp[1]), float64(sp[2])}
		idx := nearestColorThresholdModPeach(pick, srcPx, peachW[y][x], palette, palLab, quads, x, y, opts.ThresholdMod)
		out[y][x] = byte(idx)
		wts := &stuckiKernelWeights
		if wrow != nil {
			wts = (*[stuckiTapCount]float64)(wrow[x*stuckiTapCount:])
		}
		stuckiSpreadError(buf, taps, wts, by, x+2,
			pr-errPal[idx][0], pg-errPal[idx][1], pb-errPal[idx][2])
	}
	if opts.Serpentine {
		stuckiScanSerpentine(h, w, ec, step)
	} else {
		stuckiScanWavefront(h, w, ec, step)
	}
	return out
}

// rgbaPixel reads pixel (x, y) (relative to img's bounds) as float RGB.
func rgbaPixel(img *image.RGBA, x, y int) [3]float64 {
	b := img.Bounds()
	i := img.PixOffset(b.Min.X+x, b.Min.Y+y)
	p := img.Pix[i : i+3 : i+3]
	return [3]float64{float64(p[0]), float64(p[1]), float64(p[2])}
}

// stuckiEdgeCtx is what error spreading needs for edge preservation.
type stuckiEdgeCtx struct {
	lum      [][]float64
	img      *image.RGBA // colour edges measured here (nil: luminance only)
	preserve float64
	h, w     int
}

// rowWeights fills dst[x*stuckiTapCount+i] with the weight of tap i for
// every pixel of row y scanned in the given direction: the kernel weight
// times the edge attenuation towards that neighbour. It reads only the
// source image, never the running error, so rows can be computed ahead of
// the serial scan on other goroutines; the products are the ones the scan
// used to form inline, so renders are unchanged.
func (ec *stuckiEdgeCtx) rowWeights(dst []float64, y int, rtl bool) {
	taps := &stuckiTapsLTR
	if rtl {
		taps = &stuckiTapsRTL
	}
	const soft2 = stuckiEdgeSoft * stuckiEdgeSoft
	// Rows y..y+2 of luminance and (colour edges) RGBA, sliced once.
	var lums [3][]float64
	var pix [3][]uint8
	for r := range 3 {
		if y+r < ec.h {
			lums[r] = ec.lum[y+r]
			if ec.img != nil {
				b := ec.img.Bounds()
				pix[r] = ec.img.Pix[ec.img.PixOffset(b.Min.X, b.Min.Y+y+r):]
			}
		}
	}
	for x := range ec.w {
		centerLum := lums[0][x]
		var center [3]float64
		if ec.img != nil {
			p := pix[0][4*x : 4*x+3 : 4*x+3]
			center = [3]float64{float64(p[0]), float64(p[1]), float64(p[2])}
		}
		d := (*[stuckiTapCount]float64)(dst[x*stuckiTapCount:])
		for i := range taps {
			t := &taps[i]
			wt := t.wt
			nx := x + t.dx
			if nx >= 0 && nx < ec.w && lums[t.dy] != nil {
				nl := lums[t.dy][nx]
				if ec.img == nil {
					wt *= stuckiEdgeAttenuation(centerLum, nl, ec.preserve)
				} else {
					p := pix[t.dy][4*nx : 4*nx+3 : 4*nx+3]
					n := [3]float64{float64(p[0]), float64(p[1]), float64(p[2])}
					dr, dg, db := center[0]-n[0], center[1]-n[1], center[2]-n[2]
					l := centerLum - nl
					// Smooth (attenuation exactly 1) without the square root.
					if (dr*dr+dg*dg+db*db)/3 > soft2 || l > stuckiEdgeSoft || l < -stuckiEdgeSoft {
						wt *= stuckiEdgeAttenuationDiff(stuckiColorEdgeDiff(center, n, centerLum, nl), ec.preserve)
					}
				}
			}
			d[i] = wt
		}
	}
}

// stuckiScanSerpentine runs the scan serially, alternating direction each
// row; tap weights come from worker goroutines a few rows ahead.
func stuckiScanSerpentine(h, w int, ec *stuckiEdgeCtx, step func(x, y int, taps *[stuckiTapCount]stuckiTap, wrow []float64)) {
	var weights *stuckiWeightPipe
	if ec != nil {
		weights = startStuckiWeights(ec, true)
	}
	for y := range h {
		var wrow []float64
		if weights != nil {
			wrow = weights.row(y)
		}
		if y&1 == 1 {
			for x := w - 1; x >= 0; x-- {
				step(x, y, &stuckiTapsRTL, wrow)
			}
		} else {
			for x := range w {
				step(x, y, &stuckiTapsLTR, wrow)
			}
		}
		if weights != nil {
			weights.done()
		}
	}
}

// stuckiWaveLag is how far ahead the row above must be: pixel (x, y) may be
// dithered once row y-1 has finished pixels 0..x+stuckiWaveLag-1. Pixel x
// reads error from row y-1's pixels up to x+2; row y-1's pixel x' adds to
// row y at x'-2..x'+2 and must do so before pixel x adds to x+1 and x+2
// (same-row taps), as in a serial scan. A lag of 5 covers both, so every
// buffer cell receives its additions in serial order: the result is
// identical to a one-row-at-a-time left-to-right scan.
const stuckiWaveLag = 5

// stuckiWaveChunk is how many pixels a row finishes between progress
// updates (a power of two).
const stuckiWaveChunk = 16

// stuckiWaveWorkers is the number of rows scanned at once (0: GOMAXPROCS).
// The output does not depend on it.
var stuckiWaveWorkers = 0

// stuckiScanWavefront runs a left-to-right raster scan with many rows in
// flight, each trailing the row above by stuckiWaveLag pixels (a wavefront).
func stuckiScanWavefront(h, w int, ec *stuckiEdgeCtx, step func(x, y int, taps *[stuckiTapCount]stuckiTap, wrow []float64)) {
	if h == 0 || w == 0 {
		return
	}
	workers := stuckiWaveWorkers
	if workers <= 0 {
		workers = runtime.GOMAXPROCS(0)
	}
	workers = max(1, min(workers, h))
	progress := make([]atomic.Int32, h) // pixels finished per row
	var next atomic.Int64
	var wg sync.WaitGroup
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var wrow []float64
			if ec != nil {
				wrow = make([]float64, w*stuckiTapCount)
			}
			for {
				y := int(next.Add(1) - 1)
				if y >= h {
					return
				}
				if ec != nil {
					ec.rowWeights(wrow, y, false)
				}
				var above *atomic.Int32
				if y > 0 {
					above = &progress[y-1]
				}
				ready := 0 // pixels of row y-1 known finished
				for x := range w {
					if above != nil {
						need := min(x+stuckiWaveLag, w)
						for spin := 0; ready < need; spin++ {
							if ready = int(above.Load()); ready < need && spin >= 64 {
								runtime.Gosched()
							}
						}
					}
					step(x, y, &stuckiTapsLTR, wrow)
					// Publish progress in chunks: fewer stores to a line the
					// row below is polling.
					if x&(stuckiWaveChunk-1) == stuckiWaveChunk-1 || x == w-1 {
						progress[y].Store(int32(x + 1))
					}
				}
			}
		}()
	}
	wg.Wait()
}

// stuckiWeightsAhead is how many rows of tap weights may be computed ahead
// of the scan (ring buffer size).
const stuckiWeightsAhead = 32

// stuckiWeightPipe computes rowWeights on worker goroutines, up to
// stuckiWeightsAhead rows ahead of the serial error-diffusion scan, which
// takes each row with row(y) and hands its slot back with done().
type stuckiWeightPipe struct {
	ring  [stuckiWeightsAhead][]float64
	ready []chan struct{}
	slots chan struct{}
	next  atomic.Int64
}

func startStuckiWeights(ec *stuckiEdgeCtx, serpentine bool) *stuckiWeightPipe {
	p := &stuckiWeightPipe{
		ready: make([]chan struct{}, ec.h),
		slots: make(chan struct{}, stuckiWeightsAhead),
	}
	for y := range p.ready {
		p.ready[y] = make(chan struct{})
	}
	for i := range p.ring {
		p.ring[i] = make([]float64, ec.w*stuckiTapCount)
		p.slots <- struct{}{}
	}
	workers := max(1, min(runtime.GOMAXPROCS(0)-1, ec.h))
	for range workers {
		go func() {
			for {
				<-p.slots
				y := int(p.next.Add(1) - 1)
				if y >= ec.h {
					return
				}
				ec.rowWeights(p.ring[y%stuckiWeightsAhead], y, serpentine && y&1 == 1)
				close(p.ready[y])
			}
		}()
	}
	return p
}

// row waits for row y's weights; rows must be taken in order, each followed
// by done().
func (p *stuckiWeightPipe) row(y int) []float64 {
	<-p.ready[y]
	return p.ring[y%stuckiWeightsAhead]
}

// done frees the current row's slot for the row stuckiWeightsAhead later.
func (p *stuckiWeightPipe) done() { p.slots <- struct{}{} }

// stuckiTap is one Stucki error tap: offset from the current pixel and weight.
type stuckiTap struct {
	dy, dx int
	wt     float64
}

const stuckiTapCount = 12

func makeStuckiTaps(dir int) [stuckiTapCount]stuckiTap {
	const sA, sB, sC, sD = 8.0 / 42, 4.0 / 42, 2.0 / 42, 1.0 / 42
	// Kernel (dir = +1 is left to right; serpentine rows mirror dx):
	//	. . * A B
	//	C B A B C
	//	D C B C D
	// The order is fixed: it is the order error is added, so changing it
	// would change floating-point sums and therefore renders.
	taps := [stuckiTapCount]stuckiTap{
		{0, 1, sA}, {0, 2, sB},
		{1, -2, sC}, {1, -1, sB}, {1, 0, sA}, {1, 1, sB}, {1, 2, sC},
		{2, -2, sD}, {2, -1, sC}, {2, 0, sB}, {2, 1, sC}, {2, 2, sD},
	}
	if dir < 0 {
		// Right to left, in the order the RTL pass always added them.
		taps = [stuckiTapCount]stuckiTap{
			{0, -1, sA}, {0, -2, sB},
			{1, 2, sC}, {1, 1, sB}, {1, 0, sA}, {1, -1, sB}, {1, -2, sC},
			{2, 2, sD}, {2, 1, sC}, {2, 0, sB}, {2, -1, sC}, {2, -2, sD},
		}
	}
	return taps
}

var stuckiTapsLTR, stuckiTapsRTL = makeStuckiTaps(1), makeStuckiTaps(-1)

// stuckiKernelWeights are the tap weights without edge preservation (the
// same in both directions: RTL mirrors dx only).
var stuckiKernelWeights = func() (w [stuckiTapCount]float64) {
	for i, t := range stuckiTapsLTR {
		w[i] = t.wt
	}
	return
}()

// stuckiSpreadError distributes quantization error over the Stucki taps with
// the given per-tap weights (stuckiKernelWeights, or edge-attenuated ones from
// rowWeights). buf has two pixels of padding on every side, so every tap lands
// inside it.
func stuckiSpreadError(buf [][]float64, taps *[stuckiTapCount]stuckiTap, wts *[stuckiTapCount]float64, by, xc int, er, eg, eb float64) {
	for i := range taps {
		t := &taps[i]
		wt := wts[i]
		row := buf[by+t.dy]
		base := (xc + t.dx) * 3
		row[base] += er * wt
		row[base+1] += eg * wt
		row[base+2] += eb * wt
	}
}

func pixelLuminance(c color.Color) float64 {
	r, g, b, _ := c.RGBA()
	return pixelLuminanceRGB(uint8(r>>8), uint8(g>>8), uint8(b>>8))
}

func pixelLuminanceRGB(r, g, b uint8) float64 {
	return 0.2126*float64(r) + 0.7152*float64(g) + 0.0722*float64(b)
}

// asRGBA returns img if it is already *image.RGBA; otherwise a drawn copy.
func asRGBA(img image.Image) *image.RGBA {
	if rgba, ok := img.(*image.RGBA); ok {
		return rgba
	}
	if li, ok := img.(*labImage); ok {
		return li.toRGBA()
	}
	return imageToRGBA(img)
}

// stuckiEdgeAttenuation scales error diffusion across an edge. Smooth neighbors
// get full transfer; hard edges (lightning, cloud boundary) get much less.
func stuckiEdgeAttenuation(lumA, lumB, preserve float64) float64 {
	return stuckiEdgeAttenuationDiff(math.Abs(lumA-lumB), preserve)
}

// stuckiColorEdgeDiff is the edge strength between two source pixels on the
// luminance scale: RGB distance / sqrt(3) equals the luminance step for a grey
// change, and also registers equal-luminance hue changes. Never less than the
// luminance step itself.
func stuckiColorEdgeDiff(a, b [3]float64, lumA, lumB float64) float64 {
	dr, dg, db := a[0]-b[0], a[1]-b[1], a[2]-b[2]
	d := math.Sqrt((dr*dr + dg*dg + db*db) / 3)
	if l := math.Abs(lumA - lumB); l > d {
		return l
	}
	return d
}

func stuckiEdgeAttenuationDiff(diff, preserve float64) float64 {
	if preserve <= 0 {
		return 1
	}
	if diff <= stuckiEdgeSoft {
		return 1
	}
	if diff >= stuckiEdgeHard {
		return 1 - preserve
	}
	t := (diff - stuckiEdgeSoft) / (stuckiEdgeHard - stuckiEdgeSoft)
	return 1 - preserve*t
}

// StuckiTwoPalette runs Stucki error diffusion in displayPalette (P2) space
// after shared LAB/portrait/pre-dither preprocessing.
// Map indices to send values with RenderIndicesToRGB (Samsung P1) or indicesToHi (InkJoy).
func StuckiTwoPalette(img image.Image, displayPalette [][3]float64, pipe ColorPipeline, flatRGB bool, opts stuckiOptions) [][]byte {
	// A crop wider than the photo: only the photo is processed (crop_pad.go).
	if p, ok := img.(*paddedImage); ok {
		return ditherPadded(p, displayPalette, func(photo image.Image) [][]byte {
			return StuckiTwoPalette(photo, displayPalette, pipe, flatRGB, opts)
		})
	}
	// An image drawn only in the panel's own ink colours (an ink swatch chart)
	// is already separated: every pixel is its ink, dot for dot. Dithering it
	// would let colour detail and threshold modulation reshuffle the pattern.
	if idx, ok := inkSeparated(img, displayPalette); ok {
		return idx
	}
	// Photos go to float LAB once here and stay there through every stage
	// (see labImage); they come back to 8-bit sRGB once for the dither and
	// once for detailSrc.
	mono, isPhoto := false, false
	if !flatRGB && moreColorsThan(img, 6) {
		li := toLabImage(img)
		switch {
		case isMonochrome(li):
			// Black and white: the panel's own grey, black and white ink only.
			mono = true
			li = desaturated(li)
			pipe.LABChromaEnabled = false
		case pipe.AutoWhiteBalance:
			if g, ok := whiteBalanceGains(li); ok {
				li = applyWhiteBalance(li, g)
			}
		}
		if pipe.PeopleLikely && !mono && !hasRealWhites(li) {
			if g, ok := warmWhiteGains(li, warmWhiteStrength); ok {
				li = applyWhiteBalance(li, g)
			}
		}
		img = li
		isPhoto = true
		if pipe.ChromaCompensation && !mono {
			pipe.chromaGains = chromaGainsFor(displayPalette)
			pipe.chromaCap = gamutLUTFor(displayPalette)
		}
	}
	if shouldSharpen(pipe, img, flatRGB) {
		img = sharpenL(img, pipe.SharpenAmount, pipe.SharpenRadius, sharpenThresholdL)
	}
	// ColorDetail and ColorEdges read the photo as it is here, before tone
	// and colour processing: chroma boost / ink affinity can leave small
	// colour steps in a smooth sky, which read as edges and seamed it.
	photo := img
	src := img
	// The ray pass was tuned on the 10"'s black-anchored DR fit, whose
	// highlights sit well under panel white (L*≈51 at 3.5 stops); its face/blown
	// thresholds are absolute L*. Fed brighter output it flattens faces, and on a
	// panel with a lighter black (28.5": 3.5 stops from L*19 reaches L*≈65) it
	// pulls the skin around a specular highlight down and leaves a hard-edged
	// patch. So people photos (the only ones ray runs on) are fitted from black
	// in the 10" range on every panel, run through ray there, then stretched over
	// the actual panel's full black..white range.
	ray := shouldApplyInkAffinityRay(pipe, img, flatRGB)
	fitPalette := displayPalette
	if ray {
		pipe.LABDynamicRangeFromBlack = true
		fitPalette = rayFitPalette
	}
	fitDR := false
	if shouldApplyLABProcessing(pipe, img, flatRGB, opts.DynamicRange) {
		src = ApplyLABProcessing(img, pipe, fitPalette, opts.DynamicRange)
		fitDR = opts.DynamicRange && pipe.LABDynamicRangeStops > 0
	}
	if ray {
		src = ApplyInkAffinityRay(src, displayPalette, pipe.LABInkAffinityRayStrength, pipe.PortraitEnhance)
		if fitDR {
			src = remapRayDRSpan(src, pipe, rayFitPalette, displayPalette)
		}
		if opts.EdgePreserve < 0.7 {
			opts.EdgePreserve = 0.7
		}
	} else {
		if shouldApplyInkAffinity(pipe, src, flatRGB) {
			src = ApplyInkAffinity(src, displayPalette, pipe.LABInkAffinityStrength, pipe.PortraitEnhance)
		}
	}
	if pipe.PortraitEnhance && pipe.PortraitStrength > 0 && !flatRGB {
		src = ApplySkinToneProcessing(src, pipe.PortraitStrength)
	}
	if mono {
		// Black and white renders in the panel's own grey (silver/blue).
		// Colour photos keep true neutral: shifted onto the lounge's bluish
		// grey axis, gravel and white paint read blue and the two yellows of
		// Mum & Dad @ Winery's house merged (checked on the lounge, 13 Dec 2026).
		src = adaptToPanelNeutral(src, displayPalette)
	}
	if flatRGB {
		opts.ColorDetail = 0
		opts.ColorEdges = false
	} else {
		opts.detailSrc = photo
	}
	if !flatRGB {
		src = applyGamutMap(src, displayPalette)
	}
	// The swaps' target is the dither's, before its pre-dither noise.
	swapTarget := src
	if opts.PreDither && !flatRGB {
		src = applyPreDitherNoise(src, stuckiPreDitherNoise)
	}
	if !isPhoto {
		// Flat graphics skip the photo processing that brings colours within
		// the panel's reach; a pure green would then be perceptually nearest
		// the yellow ink every time (the clamped error can't steer it back).
		opts.PerceptualInk = false
	}
	if mono {
		// Black (0) and white (1) are the first two inks of every palette,
		// so the indices mean the same in the full palette.
		return StuckiDither(src, displayPalette[:2], opts)
	}
	idx := StuckiDither(src, displayPalette, opts)
	if isPhoto {
		swapForDetail(idx, displayPalette, photo, swapTarget)
	}
	return idx
}

func applyPreDitherNoise(img image.Image, strength float64) *image.RGBA {
	src := asRGBA(img)
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	out := image.NewRGBA(b)

	// Luminance once (Pix), then gradient weight is neighbor lookups in that grid.
	// Both passes are per-pixel pure (the noise is a hash of x, y), so rows
	// run in parallel.
	lum := make([]float64, w*h)
	parallelRows(h, func(y0, y1 int) {
		for y := y0; y < y1; y++ {
			row := src.Pix[src.PixOffset(b.Min.X, b.Min.Y+y):]
			base := y * w
			for x := 0; x < w; x++ {
				i := x * 4
				lum[base+x] = pixelLuminanceRGB(row[i], row[i+1], row[i+2])
			}
		}
	})

	parallelRows(h, func(y0, y1 int) {
		for y := y0; y < y1; y++ {
			srcRow := src.Pix[src.PixOffset(b.Min.X, b.Min.Y+y):]
			dstRow := out.Pix[out.PixOffset(b.Min.X, b.Min.Y+y):]
			py := b.Min.Y + y
			for x := 0; x < w; x++ {
				px := b.Min.X + x
				i := x * 4
				wt := preDitherGradientWeightLum(lum, w, h, x, y)
				r := float64(srcRow[i]) + preDitherNoiseSample(px, py, 0)*strength*wt
				g := float64(srcRow[i+1]) + preDitherNoiseSample(px, py, 1)*strength*wt
				bl := float64(srcRow[i+2]) + preDitherNoiseSample(px, py, 2)*strength*wt
				dstRow[i] = uint8(clamp255(r))
				dstRow[i+1] = uint8(clamp255(g))
				dstRow[i+2] = uint8(clamp255(bl))
				dstRow[i+3] = srcRow[i+3]
			}
		}
	})
	return out
}

// preDitherGradientWeight is 0 on flat regions and sharp edges, peaking on smooth
// gradients where Stucki banding is most visible (sky, water, soft shadows).
func preDitherGradientWeight(img image.Image, x, y int) float64 {
	src := asRGBA(img)
	b := src.Bounds()
	// x,y are absolute image coords (same as historical At-based API).
	lx, ly := x-b.Min.X, y-b.Min.Y
	w, h := b.Dx(), b.Dy()
	if lx < 0 || ly < 0 || lx >= w || ly >= h {
		return 0
	}
	lum := make([]float64, w*h)
	for yy := 0; yy < h; yy++ {
		row := src.Pix[src.PixOffset(b.Min.X, b.Min.Y+yy):]
		base := yy * w
		for xx := 0; xx < w; xx++ {
			i := xx * 4
			lum[base+xx] = pixelLuminanceRGB(row[i], row[i+1], row[i+2])
		}
	}
	return preDitherGradientWeightLum(lum, w, h, lx, ly)
}

func preDitherGradientWeightLum(lum []float64, w, h, x, y int) float64 {
	const flatCutoff = 0.75
	const fullGrad = 10.0
	const edgeCutoff = 28.0

	c := lum[y*w+x]
	var spread float64
	for _, o := range [][2]int{{0, -1}, {0, 1}, {-1, 0}, {1, 0}} {
		nx, ny := x+o[0], y+o[1]
		if nx < 0 || nx >= w || ny < 0 || ny >= h {
			continue
		}
		d := math.Abs(lum[ny*w+nx] - c)
		if d > spread {
			spread = d
		}
	}
	if spread <= flatCutoff || spread >= edgeCutoff {
		return 0
	}
	wt := (spread - flatCutoff) / (fullGrad - flatCutoff)
	if wt > 1 {
		return 1
	}
	if wt < 0 {
		return 0
	}
	return wt
}

// preDitherNoiseSample returns dither jitter in [-1,1) for pixel (x,y), channel
// c. Backed by a blue-noise mask (see dither_bluenoise.go) rather than a white-
// noise hash, so the pre-dither and Zhou–Fang threshold jitter read as fine
// high-frequency texture instead of low-frequency grain in smooth regions.
func preDitherNoiseSample(x, y, c int) float64 {
	return ditherNoise(x, y, c)
}

// ditherNoise is the jitter source behind preDitherNoiseSample; a var only so
// tests can A/B it against white noise.
var ditherNoise = blueNoiseSample

// RenderIndicesToRGB writes sendPalette (P1) RGB for each ink index.
func RenderIndicesToRGB(indices [][]byte, sendPalette [][3]float64) image.Image {
	return renderIndicesToRGB(indices, sendPalette)
}

// RemapSamsungSendPNGToDisplay rewrites a P1 send PNG to P2 display colors for hub preview.
func RemapSamsungSendPNGToDisplay(pngData []byte) ([]byte, error) {
	img, err := png.Decode(bytes.NewReader(pngData))
	if err != nil {
		return nil, err
	}
	b := img.Bounds()
	out := image.NewRGBA(b)
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			r8, g8, b8, a8 := img.At(x, y).RGBA()
			r, g, bv := uint8(r8>>8), uint8(g8>>8), uint8(b8>>8)
			idx := samsungSendIndexForRGB(r, g, bv)
			p := PaletteSamsungDisplay[idx]
			out.SetRGBA(x, y, color.RGBA{
				R: uint8(p[0]), G: uint8(p[1]), B: uint8(p[2]), A: uint8(a8 >> 8),
			})
		}
	}
	return encodePNG(out), nil
}

func samsungSendIndexForRGB(r, g, b uint8) int {
	for i, c := range PaletteSamsungSend {
		if uint8(c[0]) == r && uint8(c[1]) == g && uint8(c[2]) == b {
			return i
		}
	}
	return nearestColor([3]float64{float64(r), float64(g), float64(b)}, PaletteSamsungSend[:])
}

// ApplyLABProcessing applies optional LAB chroma, highlight rolloff, and/or shadow lift before dithering.
// displayPalette sets the black/white L* targets for dynamic-range fitting (P2 inks for the target frame).
func ApplyLABProcessing(img image.Image, pipe ColorPipeline, displayPalette [][3]float64, fitDynamicRange bool) image.Image {
	working := img
	if fitDynamicRange && pipe.LABDynamicRangeStops > 0 {
		outLoL, outHiL := displayPaletteDRRange(displayPalette)
		working = applyLABDynamicRangeFit(working, pipe, outLoL, outHiL)
	}
	if !pipe.LABChromaEnabled && pipe.chromaGains == nil && !pipe.LABHighlightEnabled && !pipe.LABShadowEnabled {
		return working
	}

	return labMap(working, func(_, _ int, lab *[3]float64) bool {
		if g := pipe.chromaGains; g != nil {
			k := g.at(*lab)
			// Only as far as the panel reaches: beyond it the dither
			// collapses to solid ink (a blue top and jeans lost their folds).
			if cg := pipe.chromaCap; cg != nil && k > 1 {
				if c, h, _, _ := cg.polar(*lab); c > 0 {
					if cm := cg.at(lab[0], h); c*k > cm {
						k = max(1, cm/c)
					}
				}
			}
			lab[1] *= k
			lab[2] *= k
		}
		if pipe.LABChromaEnabled && pipe.LABChromaStrength > 0 {
			chroma := 1.0 + 0.3*pipe.LABChromaStrength
			lab[1] *= chroma
			lab[2] *= chroma
		}

		if pipe.LABHighlightEnabled && pipe.LABHighlightStrength > 0 {
			lab[0] = applyLABHighlightTone(*lab, pipe.LABHighlightStrength)
		}

		if pipe.LABShadowEnabled && pipe.LABShadowStrength > 0 {
			L := lab[0]
			t := (25.0 - L) / 25.0
			if t < 0 {
				t = 0
			} else if t > 1 {
				t = 1
			}
			lift := t * t * (3.0 - 2.0*t)
			lift = shadowLiftOnSkin(*lab, lift, pipe.PortraitEnhance)
			lab[0] = L + lift*20.0*pipe.LABShadowStrength
		}
		return true
	})
}

// applyLABDynamicRangeFit maps scene luminance (1st..99th percentile L*)
// log-linearly onto the panel's whole black..white range, so highlights land on
// white ink and shadows on black rather than greys the dither has to build from
// scattered dots. A shorter N-stop span (the setting) faded every photo: hung
// from white it lifted the 10"'s blacks to L*≈29, climbing from black it capped
// its whites at L*≈51.
//
// pipe.LABDynamicRangeFromBlack is the exception: the ray pass's working space,
// N stops up from black, which StuckiTwoPalette stretches to the full panel
// range after ray (remapRayDRSpan).
func applyLABDynamicRangeFit(img image.Image, pipe ColorPipeline, outLoL, outHiL float64) image.Image {
	// One LAB conversion serves both the percentiles and the mapping.
	labs := newLabGrid(img)
	inLoL, inHiL := luminancePercentilesGrid(labs, 0.01, 0.99)
	if inHiL-inLoL < 0.5 {
		inHiL = inLoL + 0.5
	}
	stops := pipe.LABDynamicRangeStops
	if stops <= 0 {
		stops = 4
	}
	if !pipe.LABDynamicRangeFromBlack {
		stops = math.Inf(1) // span = panel black..white (drOutputSpanY floors at black)
	}
	if outHiL <= outLoL {
		outLoL, outHiL = 12, 75
	}

	return labMapGrid(img, labs, func(_, _ int, lab *[3]float64) bool {
		lab[0] = mapLABDynamicRange(lab[0], inLoL, inHiL, outLoL, outHiL, stops, pipe.LABDynamicRangeFromBlack)
		return true
	})
}

func luminancePercentiles(img image.Image, loPct, hiPct float64) (loL, hiL float64) {
	return luminancePercentilesGrid(newLabGrid(img), loPct, hiPct)
}

// luminancePercentilesGrid is luminancePercentiles on an image's LAB grid.
func luminancePercentilesGrid(g *labGrid, loPct, hiPct float64) (loL, hiL float64) {
	const scale = 10
	const bins = 1001
	hist := make([]int, bins)
	total := 0
	for _, lab := range g.lab {
		bin := int(lab[0] * scale)
		if bin < 0 {
			bin = 0
		} else if bin >= bins {
			bin = bins - 1
		}
		hist[bin]++
		total++
	}
	if total == 0 {
		return 0, 100
	}
	loCount := int(float64(total) * loPct)
	hiCount := int(float64(total) * hiPct)
	if hiCount >= total {
		hiCount = total - 1
	}
	cum := 0
	loBin, hiBin := 0, bins-1
	loFound := false
	for i, c := range hist {
		cum += c
		if !loFound && cum > loCount {
			loBin = i
			loFound = true
		}
		if cum >= hiCount {
			hiBin = i
			break
		}
	}
	return float64(loBin) / scale, float64(hiBin) / scale
}

// drOutputSpanY is the DR fit's output span as linear Y. By default the N-stop
// span hangs down from panel white, floored at panel black. Climbing from black
// instead (fromBlack) caps scene white well below panel white when N is under
// the panel's range — on the 28.5", L*≈65: skies and white walls become
// speckled grey — but it is the space the ray pass was tuned in, so people
// photos are fitted that way and remapped after ray (see remapRayDRSpan).
func drOutputSpanY(outLoL, outHiL, stops float64, fromBlack bool) (botY, topY float64) {
	if fromBlack {
		botY = labLToLinearY(outLoL)
		topY = math.Min(botY*math.Pow(2, stops), labLToLinearY(outHiL))
		if topY <= botY*1.001 {
			topY = botY * 1.001
		}
		return botY, topY
	}
	topY = labLToLinearY(outHiL)
	botY = math.Max(topY/math.Pow(2, stops), labLToLinearY(outLoL))
	if botY >= topY/1.001 {
		botY = topY / 1.001
	}
	return botY, topY
}

// drFitParams returns the panel L* range and stop count the DR fit uses.
func drFitParams(pipe ColorPipeline, displayPalette [][3]float64) (outLoL, outHiL, stops float64) {
	outLoL, outHiL = displayPaletteDRRange(displayPalette)
	if outHiL <= outLoL {
		outLoL, outHiL = 12, 75
	}
	stops = pipe.LABDynamicRangeStops
	if stops <= 0 {
		stops = 4
	}
	return outLoL, outHiL, stops
}

// rayFitPalette sets the ray pass's working DR range on every panel: the 10"
// it was tuned on (L* 13.9–86.0).
var rayFitPalette = PaletteInkJoyDisplay[:]

// remapRayDRSpan stretches an image fitted into fitPalette's black-anchored DR
// span (the ray pass's working space, where highlights top out near L*51) over
// displayPalette's whole black..white range, log-linearly in Y. The fit is
// log-linear in the scene, so this is the same as fitting the scene to the full
// panel range, except that the ray pass's face edits ride along unchanged
// relative to everything else: faces keep their shading, and highlights and
// shadows reach white and black ink.
func remapRayDRSpan(img image.Image, pipe ColorPipeline, fitPalette, displayPalette [][3]float64) image.Image {
	fitLoL, fitHiL, stops := drFitParams(pipe, fitPalette)
	fromBot, fromTop := drOutputSpanY(fitLoL, fitHiL, stops, true)
	outLoL, outHiL, _ := drFitParams(pipe, displayPalette)
	toBot, toTop := labLToLinearY(outLoL), labLToLinearY(outHiL)
	if fromBot == toBot && fromTop == toTop {
		return img
	}
	k := math.Log2(toTop/toBot) / math.Log2(fromTop/fromBot)
	return labMap(img, func(_, _ int, lab *[3]float64) bool {
		Y := labLToLinearY(lab[0])
		if Y <= 0 {
			return false
		}
		lab[0] = math.Min(100, linearYToLabL(toBot*math.Pow(Y/fromBot, k)))
		return true
	})
}

func mapLABDynamicRange(L, inLoL, inHiL, outLoL, outHiL, stops float64, fromBlack bool) float64 {
	inLoY := labLToLinearY(inLoL)
	inHiY := labLToLinearY(inHiL)
	if inHiY <= inLoY*1.001 {
		inHiY = inLoY * 1.001
	}
	outBotY, outTopY := drOutputSpanY(outLoL, outHiL, stops, fromBlack)

	Y := labLToLinearY(L)
	logInLo := math.Log2(inLoY)
	logInHi := math.Log2(inHiY)
	denom := logInHi - logInLo
	if denom < 1e-6 {
		return outLoL + (outHiL-outLoL)*(L-inLoL)/(inHiL-inLoL)
	}
	t := (math.Log2(math.Max(Y, inLoY)) - logInLo) / denom
	if t < 0 {
		t = 0
	} else if t > 1 {
		t = 1
	}
	outY := outBotY * math.Pow(outTopY/outBotY, t)
	return linearYToLabL(outY)
}

func labLToLinearY(L float64) float64 {
	fy := (L + 16.0) / 116.0
	if fy <= 0 {
		return 1e-8
	}
	return fy * fy * fy
}

func linearYToLabL(Y float64) float64 {
	if Y <= 0 {
		return 0
	}
	return 116.0*math.Cbrt(Y) - 16.0
}

// displayPaletteDRRange maps scene DR to neutral gray lightness at each ink's luminance
// (avoids chromatic black/white L* skewing neutrals toward green on InkJoy).
func displayPaletteDRRange(pal [][3]float64) (lo, hi float64) {
	lo = neutralGrayLABL(pal[0])
	hi = neutralGrayLABL(pal[1])
	if hi <= lo {
		return 12, 75
	}
	return lo, hi
}

func neutralGrayLABL(rgb255 [3]float64) float64 {
	lin := [3]float64{
		srgbUnitToLinear(rgb255[0] / 255),
		srgbUnitToLinear(rgb255[1] / 255),
		srgbUnitToLinear(rgb255[2] / 255),
	}
	Y := 0.2126*lin[0] + 0.7152*lin[1] + 0.0722*lin[2]
	return linearYToLabL(Y)
}

func srgbUnitToLinear(v float64) float64 {
	if v <= 0.04045 {
		return v / 12.92
	}
	return math.Pow((v+0.055)/1.055, 2.4)
}

func labLSpanStops(loL, hiL float64) float64 {
	loY := labLToLinearY(loL)
	hiY := labLToLinearY(hiL)
	if loY <= 0 || hiY <= loY {
		return 0
	}
	return math.Log2(hiY / loY)
}

// applyLABHighlightTone compresses bright blue skies so they dither with color instead
// of blowing to white, then darkens blue reflections slightly. Neutral or mid-bright
// highlights (snow, mountain rock) are left alone — only L≥58 blues get sky compression.
func applyLABHighlightTone(lab [3]float64, strength float64) float64 {
	if strength <= 0 {
		return lab[0]
	}
	out := lab[0]
	orig := lab[0]

	if sky := highlightSkyWeight(lab); sky > 0 {
		effective := strength * sky
		const knee = 48.0
		if out > knee {
			excess := out - knee
			keep := 1.0 - 1.0*effective
			if keep < 0.08 {
				keep = 0.08
			}
			out = knee + excess*keep
		}
		if orig > 58 {
			t := (orig - 58.0) / 36.0
			if t > 1 {
				t = 1
			}
			shade := t * t * (3.0 - 2.0*t)
			out -= shade * 11.0 * effective
		}
	}

	if water := highlightWaterWeight(lab); water > 0 {
		effective := strength * water
		t := (orig - 34.0) / 18.0
		if t > 1 {
			t = 1
		}
		reflShade := t * (1.0 - t) * 4.0
		out -= reflShade * effective
	}

	if out < 0 {
		return 0
	}
	return out
}

// highlightSkyWeight selects bright blue sky (high L, strong negative b*).
func highlightSkyWeight(lab [3]float64) float64 {
	L, a, b := lab[0], lab[1], lab[2]
	if L < 58 {
		return 0
	}
	chroma := math.Hypot(a, b)
	if chroma < 8 || b >= -10 {
		return 0
	}
	blue := -b / 30.0
	if blue > 1 {
		blue = 1
	}
	warm := a / 25.0
	if warm < 0 {
		warm = 0
	}
	if warm > 1 {
		warm = 1
	}
	w := blue * (1.0 - warm*0.5)
	chromaW := (chroma - 8.0) / 30.0
	if chromaW > 1 {
		chromaW = 1
	}
	w *= chromaW
	if w < 0 {
		return 0
	}
	if w > 1 {
		return 1
	}
	return w
}

// highlightWaterWeight selects blue reflections and lower sky tones (L≈34–52).
func highlightWaterWeight(lab [3]float64) float64 {
	L, a, b := lab[0], lab[1], lab[2]
	if L < 34 || L > 52 {
		return 0
	}
	if b >= -5 {
		return 0
	}
	chroma := math.Hypot(a, b)
	if chroma < 8 {
		return 0
	}
	blue := -b / 25.0
	if blue > 1 {
		blue = 1
	}
	return blue * 0.85
}

// skyBlueWeight is the max of sky and water weights (for analysis/logging).
func skyBlueWeight(lab [3]float64) float64 {
	s := highlightSkyWeight(lab)
	w := highlightWaterWeight(lab)
	if w > s {
		return w
	}
	return s
}

// ── helpers ──────────────────────────────────────────────────────────────────

func nearestColor(rgb [3]float64, palette [][3]float64) int {
	best, bestDist := 0, math.MaxFloat64
	for i, c := range palette {
		dr := rgb[0] - c[0]
		dg := rgb[1] - c[1]
		db := rgb[2] - c[2]
		d := dr*dr + dg*dg + db*db
		if d < bestDist {
			bestDist = d
			best = i
		}
	}
	return best
}

// nearestColorThresholdModPeach is a multi-level Zhou–Fang threshold
// modulation: choose between the two nearest inks by comparing the projection
// along their RGB axis to a midtone-jittered threshold (0.5 ± noise), with
// extra jitter on skin (srcPeach, the source pixel's peach weight) so peach
// midtones mix finely. Gating uses srcRGB, the original pixel, not the
// error-diffused sample. Diffusion error still uses the unmodulated sample
// (caller responsibility).
//
// With palLab (the palette's LAB) the two inks are the LAB-nearest of the
// perceptualCandidates RGB-nearest (see perceptual_ink.go), and the
// modulation measures between them in LAB.
func nearestColorThresholdModPeach(rgb, srcRGB [3]float64, srcPeach float64, palette, palLab [][3]float64, quads *inkQuads, x, y int, strength float64) int {
	if strength <= 0 && palLab == nil {
		return nearestColor(rgb, palette)
	}
	best, second := 0, -1
	bestD, secondD := math.MaxFloat64, math.MaxFloat64
	var pl [3]float64
	var candidate uint8 // bit i: ink i may be chosen (perceptual choice)
	if palLab != nil {
		pl = pickLab(rgb)
		if quads != nil {
			candidate = quads.maskFor(srcRGB)
		}
		if candidate == 0 {
			candidate = rgbNearestSet(rgb, palette, perceptualCandidates)
		}
	}
	for i, c := range palette {
		var d float64
		if palLab != nil {
			if candidate&(1<<i) == 0 {
				continue
			}
			q := palLab[i]
			e0, e1, e2 := pl[0]-q[0], pl[1]-q[1], pl[2]-q[2]
			d = e0*e0 + e1*e1 + e2*e2
		} else {
			dr := rgb[0] - c[0]
			dg := rgb[1] - c[1]
			db := rgb[2] - c[2]
			d = dr*dr + dg*dg + db*db
		}
		if d < bestD {
			second, secondD = best, bestD
			best, bestD = i, d
			continue
		}
		if d < secondD {
			second, secondD = i, d
		}
	}
	if strength <= 0 || second < 0 || secondD >= math.MaxFloat64/2 {
		return best
	}
	srcLum := 0.2126*srcRGB[0] + 0.7152*srcRGB[1] + 0.0722*srcRGB[2]
	mid := stuckiMidtoneModWeight(srcLum)
	if mid < 0.04 {
		return best
	}
	// t = 0 at best ink, 1 at second-nearest, measured in the space the two
	// were chosen in (with LAB choice an RGB projection can disagree with it).
	b, sc, p := palette[best], palette[second], rgb
	minLen2 := 1.0
	if palLab != nil {
		b, sc, p = palLab[best], palLab[second], pl
		minLen2 = 0.01
	}
	vx, vy, vz := sc[0]-b[0], sc[1]-b[1], sc[2]-b[2]
	len2 := vx*vx + vy*vy + vz*vz
	if len2 < minLen2 {
		return best
	}
	t := ((p[0]-b[0])*vx + (p[1]-b[1])*vy + (p[2]-b[2])*vz) / len2
	amp := (strength / 50.0) * mid
	if srcPeach > 0.02 {
		amp += stuckiPeachThresholdExtra * srcPeach
	}
	if t >= 0.5+preDitherNoiseSample(x, y, 3)*amp {
		return second
	}
	return best
}

// stuckiMidtoneModWeight peaks across midtones for mild Zhou–Fang jitter.
func stuckiMidtoneModWeight(lum float64) float64 {
	// Smooth bump: 0 at L≤15 / L≥245, ~1 around L=90–185.
	if lum <= 15 || lum >= 245 {
		return 0
	}
	var t float64
	switch {
	case lum < 90:
		t = (lum - 15) / 75
	case lum > 185:
		t = (245 - lum) / 60
	default:
		return 1
	}
	return smoothstep01(t)
}

// Peach/skin locus center in LAB (approx RGB 210,160,140). The skin threshold
// jitter (stuckiPeachThresholdExtra) uses a fairly wide neighbourhood around
// that center so cheek/shadow/highlight peach all mix finely; weight still
// drops toward zero off the skin locus.
const (
	stuckiPeachL      = 68.0
	stuckiPeachA      = 20.0
	stuckiPeachB      = 22.0
	stuckiPeachSigmaL = 24.0
	stuckiPeachSigmaC = 20.0
)

func stuckiPeachWeightLAB(lab [3]float64) float64 {
	dL := (lab[0] - stuckiPeachL) / stuckiPeachSigmaL
	da := (lab[1] - stuckiPeachA) / stuckiPeachSigmaC
	db := (lab[2] - stuckiPeachB) / stuckiPeachSigmaC
	r2 := dL*dL + da*da + db*db
	w := math.Exp(-r2)
	if w < 0.02 {
		return 0
	}
	return w
}

func clamp255(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 255 {
		return 255
	}
	return v
}

// floatTo8 maps [0,1] to 0..255, rounding to nearest. (It used to
// truncate, darkening every LAB -> sRGB conversion by half a level on
// average; with a conversion per pipeline stage that added up to ~3 levels.)
func floatTo8(v float64) uint8 {
	if v <= 0 {
		return 0
	}
	if v >= 1 {
		return 255
	}
	return uint8(v*255 + 0.5)
}

var xyzD65 = [3]float64{0.95047, 1.00000, 1.08883}
var rgbToXYZ = [3][3]float64{
	{0.4124564, 0.3575761, 0.1804375},
	{0.2126729, 0.7151522, 0.0721750},
	{0.0193339, 0.1191920, 0.9503041},
}
var xyzToRGB = [3][3]float64{
	{3.2404542, -1.5371385, -0.4985314},
	{-0.9692660, 1.8760108, 0.0415560},
	{0.0556434, -0.2040259, 1.0572252},
}

func srgbToLAB(rgb [3]float64) [3]float64 {
	lin := [3]float64{}
	for i, v := range rgb {
		if v <= 0.04045 {
			lin[i] = v / 12.92
		} else {
			lin[i] = math.Pow((v+0.055)/1.055, 2.4)
		}
	}
	xyz := [3]float64{}
	for i := range 3 {
		for j := range 3 {
			xyz[i] += rgbToXYZ[i][j] * lin[j]
		}
		xyz[i] /= xyzD65[i]
	}
	f := [3]float64{}
	for i, v := range xyz {
		if v > 0.008856 {
			f[i] = math.Cbrt(v)
		} else {
			f[i] = 7.787*v + 16.0/116
		}
	}
	return [3]float64{
		116*f[1] - 16,
		500 * (f[0] - f[1]),
		200 * (f[1] - f[2]),
	}
}

func labToSRGB(lab [3]float64) [3]float64 {
	fy := (lab[0] + 16) / 116
	fx := lab[1]/500 + fy
	fz := fy - lab[2]/200
	xyz := [3]float64{}
	for i, f := range [3]float64{fx, fy, fz} {
		if f > 0.206897 {
			xyz[i] = f * f * f
		} else {
			xyz[i] = (f - 16.0/116) / 7.787
		}
		xyz[i] *= xyzD65[i]
	}
	lin := [3]float64{}
	for i := range 3 {
		for j := range 3 {
			lin[i] += xyzToRGB[i][j] * xyz[j]
		}
		if lin[i] < 0 {
			lin[i] = 0
		} else if lin[i] > 1 {
			lin[i] = 1
		}
	}
	out := [3]float64{}
	for i, v := range lin {
		if v <= 0.0031308 {
			out[i] = 12.92 * v
		} else {
			out[i] = 1.055*math.Pow(v, 1.0/2.4) - 0.055
		}
		if out[i] < 0 {
			out[i] = 0
		} else if out[i] > 1 {
			out[i] = 1
		}
	}
	return out
}

// nativePalette builds the 192-entry color.Palette for native PNG encoding.
func nativePalette() color.Palette {
	pal := make(color.Palette, 256)
	for hiIdx, hiVal := range hiBytes {
		for loStep := range 32 {
			loVal := byte(loStep * 8)
			if loStep == 31 {
				loVal = 248
			}
			pal[hiIdx*32+loStep] = color.RGBA{R: hiVal, G: loVal, B: 0, A: 255}
		}
	}
	// Fill remaining entries with black
	for i := 192; i < 256; i++ {
		pal[i] = color.RGBA{A: 255}
	}
	return pal
}

// EncodePNG encodes an image to PNG bytes.
func encodePNG(img image.Image) []byte {
	var buf bytes.Buffer
	png.Encode(&buf, img)
	return buf.Bytes()
}

// colorDetailGrid returns pixel - GaussianBlur(pixel, sigma) per RGB channel:
// the fine detail ColorDetail amplifies at ink selection. Both separable
// passes run rows in parallel (each output pixel's arithmetic is unchanged).
func colorDetailGrid(src *image.RGBA, sigma float64) [][][3]float64 {
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	r := int(math.Ceil(sigma * 3))
	k := make([]float64, 2*r+1)
	sum := 0.0
	for i := range k {
		d := float64(i - r)
		k[i] = math.Exp(-d * d / (2 * sigma * sigma))
		sum += k[i]
	}
	for i := range k {
		k[i] /= sum
	}
	px := make([][3]float64, w*h)
	tmp := make([][3]float64, w*h)
	parallelRows(h, func(y0, y1 int) {
		for y := y0; y < y1; y++ {
			row := src.Pix[src.PixOffset(b.Min.X, b.Min.Y+y):]
			for x := range w {
				px[y*w+x] = [3]float64{float64(row[x*4]), float64(row[x*4+1]), float64(row[x*4+2])}
			}
		}
	})
	parallelRows(h, func(y0, y1 int) {
		for y := y0; y < y1; y++ {
			for x := range w {
				var acc [3]float64
				for i, kv := range k {
					p := px[y*w+clampInt(x+i-r, 0, w-1)]
					acc[0] += kv * p[0]
					acc[1] += kv * p[1]
					acc[2] += kv * p[2]
				}
				tmp[y*w+x] = acc
			}
		}
	})
	out := make([][][3]float64, h)
	parallelRows(h, func(y0, y1 int) {
		for y := y0; y < y1; y++ {
			out[y] = make([][3]float64, w)
			for x := range w {
				var acc [3]float64
				for i, kv := range k {
					p := tmp[clampInt(y+i-r, 0, h-1)*w+x]
					acc[0] += kv * p[0]
					acc[1] += kv * p[1]
					acc[2] += kv * p[2]
				}
				c := px[y*w+x]
				out[y][x] = [3]float64{c[0] - acc[0], c[1] - acc[1], c[2] - acc[2]}
			}
		}
	})
	return out
}

// inkSeparated returns img's ink indices if every pixel is exactly one of
// pal's colours.
func inkSeparated(img image.Image, pal [][3]float64) ([][]byte, bool) {
	rgba := asRGBA(img)
	b := rgba.Bounds()
	lut := make(map[[3]uint8]byte, len(pal))
	for i, c := range pal {
		if c[0] != math.Trunc(c[0]) || c[1] != math.Trunc(c[1]) || c[2] != math.Trunc(c[2]) {
			return nil, false
		}
		lut[[3]uint8{uint8(c[0]), uint8(c[1]), uint8(c[2])}] = byte(i)
	}
	out := make([][]byte, b.Dy())
	for y := range out {
		out[y] = make([]byte, b.Dx())
		row := rgba.Pix[rgba.PixOffset(b.Min.X, b.Min.Y+y):]
		for x := range out[y] {
			v, ok := lut[[3]uint8{row[4*x], row[4*x+1], row[4*x+2]}]
			if !ok {
				return nil, false
			}
			out[y][x] = v
		}
	}
	return out, true
}

func smoothstep01(t float64) float64 {
	t = max(0, min(1, t))
	return t * t * (3 - 2*t)
}

// detailSwapView is the blur (sigma, px) that stands in for the eye at
// viewing distance when swapForDetail judges a swap.
const detailSwapView = 1.0

// detailSwapFloor (L*) is the smallest difference in the photo's detail
// across a pair that dots move for: about the smallest visible, so smooth
// areas keep the dither's texture.
const detailSwapFloor = 1.0

// swapForDetail rearranges the dither's dots to bring the photo's fine
// detail back: neighbouring pixels swap inks when that brings the panel,
// blurred as the eye sees it, closer to the target lightness, which is the
// dither target's local mean (blur sigma 1.5 px) plus the photo's detail
// D (its lightness minus the same blur). Swaps keep every neighbourhood's
// inks, so the colour at viewing distance is unchanged.
//
// It is a direct binary search restricted to swaps: each swap is judged by
// the change in squared error after the blur, so a dot moves only when the
// detail it follows is big enough to be worth a whole dot's contrast. Faint
// texture is left alone (a ripple of 1 L* is not drawn as dashes of white
// ink 39 L* lighter than the red beside it), and neither is noise. The
// blur is in linear light, as the eye blends dots: in L* a mix of dark and
// light dots reads darker than it looks, and a faint dark line got lighter
// dots.
//
// Why it's needed: the gamut map moves each out-of-reach colour to the
// closest reachable one independently, which flattens local contrast where
// an area is out of reach (fine detail in the dither's target fell from
// 0.68 to 0.63 of the source's when the map arrived). Putting the detail
// back into the target pushed it out of reach again and cost colour; moving
// dots the dither has already chosen costs none.
func swapForDetail(idx [][]byte, pal [][3]float64, photo, target image.Image) {
	h := len(idx)
	if h == 0 {
		return
	}
	w := len(idx[0])
	// The eye blends neighbouring dots in linear light, so the panel and its
	// target are compared as luminance Y (0..1); the detail is measured in L*.
	inkY := make([]float64, len(pal))
	for i, c := range pal {
		inkY[i] = lstarToY(srgbToLAB(unitRGB(c))[0])
	}
	P, okP := lightnessPlane(photo, w, h)
	T, okT := lightnessPlane(target, w, h)
	if !okP || !okT {
		return
	}
	const sigma = 1.5
	bp := gaussianBlurPlane(P, w, h, sigma)
	bt := gaussianBlurPlane(T, w, h, sigma)
	D := make([]float32, w*h)
	e := make([]float32, w*h)
	for y := range h {
		for x := range w {
			i := y*w + x
			D[i] = P[i] - bp[i]
			e[i] = float32(inkY[idx[y][x]] - lstarToY(float64(bt[i]+D[i])))
		}
	}
	const gate = detailSwapFloor

	// The blurred error's energy is sum (G*e)^2; its change for a swap needs
	// c = C*e, where C = G (x) G is the blur's autocorrelation (separable).
	g := gaussianKernel(detailSwapView)
	r := len(g) / 2
	c1 := make([]float64, 4*r+1)
	for i := range g {
		for j := range g {
			c1[i+j] += g[i] * g[j]
		}
	}
	R := 2 * r
	C := func(dx, dy int) float64 { return c1[R+dx] * c1[R+dy] }
	c := convolveZero(e, w, h, c1)
	c0 := C(0, 0)
	add := func(px, py int, v float64) {
		for dy := -R; dy <= R; dy++ {
			yy := py + dy
			if yy < 0 || yy >= h {
				continue
			}
			for dx := -R; dx <= R; dx++ {
				xx := px + dx
				if xx < 0 || xx >= w {
					continue
				}
				c[yy*w+xx] += v * C(dx, dy)
			}
		}
	}
	for range 4 {
		swaps := 0
		for y := range h {
			for x := range w {
				p := y*w + x
				a := idx[y][x]
				bestQ, bestD, bestDE := -1, 0.0, 0.0
				for _, o := range [4][2]int{{1, 0}, {0, 1}, {1, 1}, {-1, 1}} {
					nx, ny := x+o[0], y+o[1]
					if nx < 0 || nx >= w || ny >= h {
						continue
					}
					q := ny*w + nx
					b := idx[ny][nx]
					if a == b {
						continue
					}
					if d := D[p] - D[q]; d < gate && d > -gate {
						continue
					}
					// p takes ink b and q ink a: the panel changes by +delta
					// at p and -delta at q.
					delta := inkY[b] - inkY[a]
					dE := 2*delta*(c[p]-c[q]) + 2*delta*delta*(c0-C(o[0], o[1]))
					if dE < bestDE {
						bestQ, bestD, bestDE = q, delta, dE
					}
				}
				if bestQ >= 0 {
					qx, qy := bestQ%w, bestQ/w
					idx[y][x], idx[qy][qx] = idx[qy][qx], idx[y][x]
					add(x, y, bestD)
					add(qx, qy, -bestD)
					swaps++
				}
			}
		}
		if swaps == 0 {
			break
		}
	}
}

// lstarToY is the relative luminance (0..1) of lightness L*.
func lstarToY(l float64) float64 {
	l = max(0, min(100, l))
	if f := (l + 16) / 116; l > 8 {
		return f * f * f
	}
	return l / 903.3
}

// lightnessPlane is img's L* as a w x h plane; false when the sizes differ.
func lightnessPlane(img image.Image, w, h int) ([]float32, bool) {
	li := toLabImage(img)
	if li.rect.Dx() != w || li.rect.Dy() != h {
		return nil, false
	}
	L := make([]float32, w*h)
	for i, p := range li.lab {
		L[i] = float32(p[0])
	}
	return L, true
}

// gaussianKernel is a normalised 1D Gaussian of radius ceil(3 sigma).
func gaussianKernel(sigma float64) []float64 {
	r := int(math.Ceil(3 * sigma))
	k := make([]float64, 2*r+1)
	sum := 0.0
	for i := range k {
		x := float64(i - r)
		k[i] = math.Exp(-x * x / (2 * sigma * sigma))
		sum += k[i]
	}
	for i := range k {
		k[i] /= sum
	}
	return k
}

// convolveZero convolves a plane with the separable kernel k (x) k, taking
// pixels outside the plane as zero.
func convolveZero(src []float32, w, h int, k []float64) []float64 {
	r := len(k) / 2
	tmp := make([]float64, w*h)
	out := make([]float64, w*h)
	parallelRows(h, func(y0, y1 int) {
		for y := y0; y < y1; y++ {
			for x := range w {
				acc := 0.0
				for j, kv := range k {
					if xx := x + j - r; xx >= 0 && xx < w {
						acc += kv * float64(src[y*w+xx])
					}
				}
				tmp[y*w+x] = acc
			}
		}
	})
	parallelRows(h, func(y0, y1 int) {
		for y := y0; y < y1; y++ {
			for x := range w {
				acc := 0.0
				for j, kv := range k {
					if yy := y + j - r; yy >= 0 && yy < h {
						acc += kv * tmp[yy*w+x]
					}
				}
				out[y*w+x] = acc
			}
		}
	})
	return out
}
