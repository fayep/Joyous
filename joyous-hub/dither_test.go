package main

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"math/rand"
	"os"
	"testing"
)

// TestNativePNGRoundtrip: encode hi/lo → native PNG → decode → identical arrays.
func TestNativePNGRoundtrip(t *testing.T) {
	const W, H = 16, 12
	hi := make([]byte, W*H)
	lo := make([]byte, W*H)
	hiBytesSet := []byte{0x01, 0x02, 0x03, 0x04, 0x06, 0x07}
	for i := range hi {
		hi[i] = hiBytesSet[i%6]
		lo[i] = byte((i % 31) * 8)
	}
	hiArr := bytesToGrid(hi, H, W)
	loArr := bytesToGrid(lo, H, W)

	png := NativeEncode(hiArr, loArr)
	hiOut, loOut := NativeDecode(png)

	for y := range H {
		for x := range W {
			if hiOut[y][x] != hiArr[y][x] {
				t.Errorf("hi mismatch at (%d,%d): got %02x want %02x", y, x, hiOut[y][x], hiArr[y][x])
			}
			if loOut[y][x] != loArr[y][x] {
				t.Errorf("lo mismatch at (%d,%d): got %02x want %02x", y, x, loOut[y][x], loArr[y][x])
			}
		}
	}
}

// TestBinRoundtrip: hi/lo → ToBin() → FromBin() → identical arrays.
func TestBinRoundtrip(t *testing.T) {
	const W, H = 8, 6
	hiArr := make([][]byte, H)
	loArr := make([][]byte, H)
	for y := range H {
		hiArr[y] = make([]byte, W)
		loArr[y] = make([]byte, W)
		for x := range W {
			hiArr[y][x] = []byte{0x01, 0x02, 0x03, 0x04, 0x06, 0x07}[(y*W+x)%6]
			loArr[y][x] = byte(((y*W + x) % 31) * 8)
		}
	}
	bin := ToBin(hiArr, loArr)
	hiOut, loOut := FromBin(bin, W, H)
	for y := range H {
		for x := range W {
			if hiOut[y][x] != hiArr[y][x] || loOut[y][x] != loArr[y][x] {
				t.Errorf("mismatch at (%d,%d)", y, x)
			}
		}
	}
}

// TestBinSize: 1600×1200 → ToBin is exactly 1600*1200*2 bytes.
func TestBinSize(t *testing.T) {
	const W, H = 1600, 1200
	hi := makeGrid(H, W, 0x01)
	lo := makeGrid(H, W, 0x00)
	bin := ToBin(hi, lo)
	if len(bin) != W*H*2 {
		t.Errorf("ToBin size: got %d want %d", len(bin), W*H*2)
	}
}

// TestBinByteOrder: hi[0,0]=0x01, lo[0,0]=0 → last two bytes are [0x01, 0x00]
// (bin is bottom-to-top, so row 0 display = last row in file).
func TestBinByteOrder(t *testing.T) {
	const W, H = 4, 4
	hi := makeGrid(H, W, 0x02) // white everywhere
	lo := makeGrid(H, W, 0x10)
	hi[0][0] = 0x01 // black at top-left display pixel
	lo[0][0] = 0x00

	bin := ToBin(hi, lo)
	// Top-left display pixel → last row in bin → bytes at len-W*2 and len-W*2+1
	lastRowStart := len(bin) - W*2
	if bin[lastRowStart] != 0x01 || bin[lastRowStart+1] != 0x00 {
		t.Errorf("top-left pixel at bin[%d:%d]: got [%02x,%02x] want [0x01,0x00]",
			lastRowStart, lastRowStart+2, bin[lastRowStart], bin[lastRowStart+1])
	}
}

// TestVerticalSweepWipe: left-to-right columns, 31 quantized steps.
func TestVerticalSweepWipe(t *testing.T) {
	lo := MakeVerticalSweepWipe(1600, 1200)
	if len(lo) != 1200 || len(lo[0]) != 1600 {
		t.Fatalf("shape: got %dx%d", len(lo[0]), len(lo))
	}
	if lo[0][0] != 0 || lo[0][1599] != 248 {
		t.Fatalf("edges: left=%d right=%d", lo[0][0], lo[0][1599])
	}
	for y := range 1200 {
		for x := range 1600 {
			if lo[y][x] != lo[0][x] {
				t.Fatalf("column %d not constant at y=%d", x, y)
			}
			v := lo[y][x]
			if v%8 != 0 || v > 248 {
				t.Errorf("invalid wipe value %d at x=%d", v, x)
			}
		}
	}
	seen := map[byte]bool{}
	for _, v := range lo[0] {
		seen[v] = true
	}
	if len(seen) < 31 {
		t.Errorf("only %d distinct wipe steps in sweep (want 31)", len(seen))
	}
}

func TestLoLadderWipe(t *testing.T) {
	lo := MakeLoLadderWipe(1600, 1200, 8, 4, 8)
	if len(lo) != 1200 || len(lo[0]) != 1600 {
		t.Fatalf("shape: got %dx%d", len(lo[0]), len(lo))
	}
	if lo[0][0] != 0 {
		t.Fatalf("tl band0: got %d want 0", lo[0][0])
	}
	if lo[299][0] != 7 {
		t.Fatalf("tl band7: got %d want 7", lo[299][0])
	}
	if lo[0][200] != 8 {
		t.Fatalf("col1 band0: got %d want 8", lo[0][200])
	}
	if lo[1199][1599] != 255 {
		t.Fatalf("br: got %d want 255", lo[1199][1599])
	}
	seen := map[byte]struct{}{}
	for y := range lo {
		for x := range lo[y] {
			seen[lo[y][x]] = struct{}{}
		}
	}
	if len(seen) != 256 {
		t.Fatalf("expected all lo values 0..255, got %d distinct", len(seen))
	}
}

func TestLoLadderPrimariesGrid(t *testing.T) {
	hi, lo := buildLoLadderPrimariesGrids(1600, 1200, 8, 4, 8, 6)
	if hi[0][0] != 0x01 || lo[0][0] != 248 {
		t.Fatalf("corner surround: hi=0x%02x lo=%d", hi[0][0], lo[0][0])
	}
	mx, my := 48, 48
	if hi[my][mx] != 0x01 || lo[my][mx] != 0 {
		t.Fatalf("cell0 tl: hi=0x%02x lo=%d", hi[my][mx], lo[my][mx])
	}
	cellW := (1600 - 2*mx) / 8
	if hi[my][mx+cellW/6+1] != 0x02 {
		t.Fatalf("cell0 white col: hi=0x%02x", hi[my][mx+cellW/6+1])
	}
	cellH := (1200 - 2*my) / 4
	if lo[my+cellH-1][mx] != 7 {
		t.Fatalf("cell0 bottom band: lo=%d want 7", lo[my+cellH-1][mx])
	}
	bin := BuildLoLadderPrimariesBin(1600, 1200)
	if len(bin) != 1600*1200*2 {
		t.Fatalf("bin len %d", len(bin))
	}
}

func TestGenLoLadderWipePNG(t *testing.T) {
	if os.Getenv("WRITE_WIPE_PNGS") == "" {
		t.Skip("set WRITE_WIPE_PNGS=1 to regenerate wipes/*.png")
	}
	lo := MakeLoLadderWipe(frameW, frameH, 8, 4, 8)
	if err := writeLoGridPNG("wipes/wipe_lo_ladder.png", lo); err != nil {
		t.Fatal(err)
	}
}

func writeLoGridPNG(path string, lo [][]byte) error {
	h, w := len(lo), len(lo[0])
	img := image.NewGray(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			img.SetGray(x, y, color.Gray{Y: lo[y][x]})
		}
	}
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()
	return png.Encode(f, img)
}

func TestUniformWipe(t *testing.T) {
	lo := MakeUniformWipe(1600, 1200, 248)
	if len(lo) != 1200 || len(lo[0]) != 1600 {
		t.Fatalf("shape: got %dx%d", len(lo[0]), len(lo))
	}
	for y := range 1200 {
		for x := range 1600 {
			if lo[y][x] != 248 {
				t.Fatalf("uniform wipe at %d,%d: got %d", x, y, lo[y][x])
			}
		}
	}
}

func TestCheckerboardWipe(t *testing.T) {
	lo := MakeCheckerboardWipe(400, 400, 100, 100, 0, 0, 0, 248)
	if lo[0][0] != 0 || lo[0][100] != 248 {
		t.Fatalf("top row tiles: %d %d", lo[0][0], lo[0][100])
	}
	if lo[100][0] != 248 || lo[100][100] != 0 {
		t.Fatalf("second row tiles: %d %d", lo[100][0], lo[100][100])
	}
	crossed := MakeCheckerboardWipe(400, 400, 200, 200, 100, 100, 0, 248)
	if crossed[0][0] == crossed[0][100] {
		t.Fatal("half-tile offset should vary lo within one hi tile width")
	}
}

func TestHorizontalLineWipe(t *testing.T) {
	lo := MakeHorizontalLineWipe(400, 62, 14)
	seen := make(map[int]struct{})
	for y := 0; y < 62; y++ {
		idx := wipeStepIndexFromByte(lo[y][0])
		if y < wipeStepCount {
			seen[idx] = struct{}{}
		}
		for x := 1; x < 400; x++ {
			if lo[y][x] != lo[y][0] {
				t.Fatalf("row %d not constant across width", y)
			}
		}
		if y > 0 {
			prev := wipeStepIndexFromByte(lo[y-1][0])
			diff := idx - prev
			if diff < 0 {
				diff = -diff
			}
			if diff > wipeStepCount/2 {
				diff = wipeStepCount - diff
			}
			if diff <= 1 {
				t.Fatalf("rows %d-%d adjacent step indices %d and %d", y-1, y, prev, idx)
			}
		}
	}
	if len(seen) != wipeStepCount {
		t.Fatalf("first %d rows: got %d distinct steps, want %d", wipeStepCount, len(seen), wipeStepCount)
	}
}

// TestClockWipeDimensions: MakeClockWipe returns correct shape and value set.
func TestClockWipeDimensions(t *testing.T) {
	lo := MakeClockWipe(1600, 1200)
	if len(lo) != 1200 {
		t.Fatalf("rows: got %d want 1200", len(lo))
	}
	if len(lo[0]) != 1600 {
		t.Fatalf("cols: got %d want 1600", len(lo[0]))
	}
	seen := map[byte]bool{}
	for _, row := range lo {
		for _, v := range row {
			if v%8 != 0 || v > 248 {
				t.Errorf("invalid wipe value %d (must be multiple of 8, ≤248)", v)
			}
			seen[v] = true
		}
	}
	// All 31 steps should appear in a 1600×1200 image.
	if len(seen) < 31 {
		t.Errorf("only %d distinct wipe steps (want 31)", len(seen))
	}
}

// TestUniqueColors6: image with exactly the 6 palette colors → UniqueColors() == 6.
func TestUniqueColors6(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 6, 1))
	palColors := [][3]uint8{
		{30, 30, 30}, {149, 162, 165}, {166, 165, 17}, {121, 23, 17}, {0, 76, 136}, {46, 91, 65},
	}
	for i, c := range palColors {
		img.SetRGBA(i, 0, color.RGBA{c[0], c[1], c[2], 255})
	}
	if n := UniqueColors(img); n != 6 {
		t.Errorf("UniqueColors: got %d want 6", n)
	}
}

// TestUniqueColorsPhoto: a gradient image has many distinct colors.
func TestUniqueColorsPhoto(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 100, 100))
	for y := range 100 {
		for x := range 100 {
			img.SetRGBA(x, y, color.RGBA{uint8(x * 2), uint8(y * 2), 128, 255})
		}
	}
	if n := UniqueColors(img); n <= 6 {
		t.Errorf("UniqueColors: got %d for gradient, want > 6", n)
	}
}

// TestSamsungTwoPaletteEncode: PNG output uses send palette, not display palette.
func TestSamsungTwoPaletteEncode(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 4, 1))
	for i := range 4 {
		img.SetRGBA(i, 0, color.RGBA{uint8(i * 60), 128, 64, 255})
	}
	indices := StuckiDither(img, PaletteSamsungDisplay[:], stuckiOptions{})
	out := RenderIndicesToRGB(indices, PaletteSamsungSend[:])
	for y := 0; y < out.Bounds().Dy(); y++ {
		for x := 0; x < out.Bounds().Dx(); x++ {
			r, g, b, _ := out.At(x, y).RGBA()
			r8, g8, b8 := uint8(r>>8), uint8(g>>8), uint8(b>>8)
			found := false
			for _, c := range PaletteSamsungSend {
				if r8 == uint8(c[0]) && g8 == uint8(c[1]) && b8 == uint8(c[2]) {
					found = true
					break
				}
			}
			if !found {
				t.Errorf("pixel (%d,%d) rgb=%d,%d,%d not in PaletteSamsungSend", x, y, r8, g8, b8)
			}
		}
	}
	// Panel white (P2) must not appear in PNG when send white is #FFFFFF.
	r, g, b, _ := out.At(0, 0).RGBA()
	if uint8(r>>8) == 169 && uint8(g>>8) == 175 {
		t.Error("output used display palette white (#A9AFAF) instead of send white")
	}
	_ = b
}

// TestStuckiTwoPaletteUsesDisplay: dither targets P2, output uses P1 send RGB.
func TestStuckiTwoPaletteUsesDisplay(t *testing.T) {
	// Solid panel-yellow in P2 space should pick yellow ink index.
	img := image.NewRGBA(image.Rect(0, 0, 8, 8))
	y := PaletteSamsungDisplay[2]
	img.Set(0, 0, color.RGBA{uint8(y[0]), uint8(y[1]), uint8(y[2]), 255})
	for x := 1; x < 8; x++ {
		for yp := 0; yp < 8; yp++ {
			img.Set(x, yp, color.RGBA{uint8(y[0]), uint8(y[1]), uint8(y[2]), 255})
		}
	}
	indices := StuckiTwoPalette(img, PaletteSamsungDisplay[:], ColorPipeline{}, false, stuckiOptions{})
	if indices[4][4] != 2 {
		t.Fatalf("expected yellow index 2, got %d", indices[4][4])
	}
	out := RenderIndicesToRGB(indices, PaletteSamsungSend[:])
	r, g, b, _ := out.At(4, 4).RGBA()
	s := PaletteSamsungSend[2]
	if uint8(r>>8) != uint8(s[0]) || uint8(g>>8) != uint8(s[1]) || uint8(b>>8) != uint8(s[2]) {
		t.Fatalf("P1 output rgb=%d,%d,%d want %v", r>>8, g>>8, b>>8, s)
	}
}

func TestRemapSamsungSendPNGToDisplay(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	s := PaletteSamsungSend[2]
	img.Set(0, 0, color.RGBA{uint8(s[0]), uint8(s[1]), uint8(s[2]), 255})
	img.Set(1, 0, color.RGBA{255, 255, 255, 255})
	p1 := encodePNG(img)
	p2, err := RemapSamsungSendPNGToDisplay(p1)
	if err != nil {
		t.Fatal(err)
	}
	out, err := png.Decode(bytes.NewReader(p2))
	if err != nil {
		t.Fatal(err)
	}
	r, g, b, _ := out.At(0, 0).RGBA()
	d := PaletteSamsungDisplay[2]
	if uint8(r>>8) != uint8(d[0]) || uint8(g>>8) != uint8(d[1]) || uint8(b>>8) != uint8(d[2]) {
		t.Fatalf("yellow pixel rgb=%d,%d,%d want P2 %v", r>>8, g>>8, b>>8, d)
	}
	r, g, b, _ = out.At(1, 0).RGBA()
	w := PaletteSamsungDisplay[1]
	if uint8(r>>8) != uint8(w[0]) || uint8(g>>8) != uint8(w[1]) || uint8(b>>8) != uint8(w[2]) {
		t.Fatalf("white pixel rgb=%d,%d,%d want P2 %v", r>>8, g>>8, b>>8, w)
	}
}

// TestStuckiOutputRange: dither output indices are all in [0,5].
func TestStuckiOutputRange(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 32, 24))
	rng := rand.New(rand.NewSource(42))
	for y := range 24 {
		for x := range 32 {
			img.SetRGBA(x, y, color.RGBA{
				uint8(rng.Intn(256)), uint8(rng.Intn(256)), uint8(rng.Intn(256)), 255,
			})
		}
	}
	indices := StuckiDither(img, PaletteInkJoy[:], stuckiOptions{})
	for y, row := range indices {
		for x, v := range row {
			if v > 5 {
				t.Errorf("index out of range at (%d,%d): %d", y, x, v)
			}
		}
	}
}

// TestLABEnhanceRange: output pixels stay in [0,255].
func TestLABEnhanceRange(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 16, 16))
	rng := rand.New(rand.NewSource(7))
	for y := range 16 {
		for x := range 16 {
			img.SetRGBA(x, y, color.RGBA{
				uint8(rng.Intn(256)), uint8(rng.Intn(256)), uint8(rng.Intn(256)), 255,
			})
		}
	}
	out := ApplyLABProcessing(img, ColorPipeline{
		LABChromaEnabled: true, LABChromaStrength: 1,
		LABHighlightEnabled: true, LABHighlightStrength: 1,
	}, PaletteSamsungDisplay[:], false)
	bounds := out.Bounds()
	for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
		for x := bounds.Min.X; x < bounds.Max.X; x++ {
			r, g, b, _ := out.At(x, y).RGBA()
			r8, g8, b8 := r>>8, g>>8, b>>8
			if r8 > 255 || g8 > 255 || b8 > 255 {
				t.Errorf("pixel out of range at (%d,%d): %d,%d,%d", x, y, r8, g8, b8)
			}
		}
	}
}

// TestLABEnhanceChroma: a neutral grey pixel should gain saturation.
func TestLABEnhanceChroma(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 1, 1))
	img.SetRGBA(0, 0, color.RGBA{128, 128, 80, 255}) // slightly warm grey
	out := ApplyLABProcessing(img, ColorPipeline{LABChromaEnabled: true, LABChromaStrength: 1}, PaletteSamsungDisplay[:], false)
	r, g, b, _ := out.At(0, 0).RGBA()
	r8, g8, b8 := int(r>>8), int(g>>8), int(b>>8)
	// The warm hue should be amplified: R and B channels should differ more
	origDiff := abs(128 - 80)
	newDiff := abs(r8 - b8)
	if newDiff <= origDiff {
		t.Errorf("LABEnhance did not increase chroma: original R-B diff=%d, enhanced=%d (r=%d g=%d b=%d)",
			origDiff, newDiff, r8, g8, b8)
	}
}

func TestStuckiEdgeAttenuation(t *testing.T) {
	if stuckiEdgeAttenuation(100, 100, stuckiEdgePreserve) != 1 {
		t.Fatal("same luminance should allow full error transfer")
	}
	if a := stuckiEdgeAttenuation(30, 200, stuckiEdgePreserve); a >= 0.7 {
		t.Fatalf("hard edge attenuation = %v, want reduced transfer", a)
	}
	// Soft face gradient (~15 L) should still pass most error.
	soft := stuckiEdgeAttenuation(80, 95, stuckiEdgePreserve)
	if soft < 0.75 {
		t.Fatalf("soft face-gradient attenuation = %v, want mostly full transfer", soft)
	}
}

func TestStuckiOptionsProdKernels(t *testing.T) {
	pipe := ColorPipeline{}
	for name, opts := range map[string]stuckiOptions{
		"InkJoy":  stuckiOptionsInkJoy(pipe),
		"Samsung": stuckiOptionsSamsung(pipe),
	} {
		if opts.Kernel != ditherKernelStucki || opts.PeachFloyd || opts.AntiRunBias != 0 {
			t.Fatalf("%s should be Stucki without the skin FS blend or anti-run, got %+v", name, opts)
		}
		if opts.ThresholdMod == 0 || opts.EdgePreserve == 0 || opts.ColorDetail == 0 || !opts.ColorEdges {
			t.Fatalf("%s should keep threshold mod, edge preserve and colour detail, got %+v", name, opts)
		}
		if !opts.Serpentine || !opts.PreDither {
			t.Fatalf("%s expected serpentine+pre-dither, got %+v", name, opts)
		}
	}
	if o := stuckiOptionsPeachFloyd(pipe); !o.PeachFloyd || o.AntiRunBias == 0 {
		t.Fatalf("stuckiOptionsPeachFloyd (swatch comparison) should keep its skin knobs, got %+v", o)
	}
	dr := stuckiOptionsFloyd(ColorPipeline{LABDynamicRangeEnabled: true})
	if !dr.DynamicRange || dr.Kernel != ditherKernelFloydSteinberg || dr.PeachFloyd {
		t.Fatalf("stuckiOptionsFloyd should stay pure FS, got %+v", dr)
	}
}

func TestStuckiPeachFloydFadesKnobs(t *testing.T) {
	peach := [3]float64{210, 160, 140}
	if stuckiPeachWeight(peach) < 0.5 {
		t.Fatalf("fixture should be peachy, weight=%v", stuckiPeachWeight(peach))
	}
	gray := [3]float64{128, 128, 128}
	// Pure Stucki knobs + peach extras can flip; PeachFloyd with fsMix=1 should
	// force nearest (knobs scaled to 0) — match by dithering a solid peach tile.
	img := image.NewRGBA(image.Rect(0, 0, 24, 16))
	for y := 0; y < 16; y++ {
		for x := 0; x < 24; x++ {
			img.Set(x, y, color.RGBA{210, 160, 140, 255})
		}
	}
	knobs := StuckiDither(img, PaletteSamsungDisplay[:], stuckiOptions{
		Serpentine: true, ThresholdMod: stuckiThresholdModStrength, AntiRunBias: stuckiAntiRunBias,
	})
	hybrid := StuckiDither(img, PaletteSamsungDisplay[:], stuckiOptionsPeachFloyd(ColorPipeline{}))
	fs := FloydSteinbergDither(img, PaletteSamsungDisplay[:])
	// Hybrid on solid peach should track FS more closely than knobbed Stucki
	// (hamming distance), not necessarily byte-identical.
	dist := func(a, b [][]byte) int {
		n := 0
		for y := range a {
			for x := range a[y] {
				if a[y][x] != b[y][x] {
					n++
				}
			}
		}
		return n
	}
	if dFS, dKn := dist(hybrid, fs), dist(hybrid, knobs); dFS >= dKn {
		t.Fatalf("peach hybrid should be closer to FS than knobs: vsFS=%d vsKnobs=%d", dFS, dKn)
	}
	_ = gray
}

func TestInkJoyTwoPaletteUsesFloydSteinberg(t *testing.T) {
	img := makeLinearGradient(48, 16, color.RGBA{R: 40, G: 40, B: 40, A: 255}, color.RGBA{R: 220, G: 220, B: 220, A: 255})
	fs := FloydSteinbergDither(img, PaletteInkJoyDisplay[:])
	via := StuckiTwoPalette(img, PaletteInkJoyDisplay[:], ColorPipeline{}, false, stuckiOptions{
		Kernel: ditherKernelFloydSteinberg, Serpentine: true,
	})
	if !bytesEqualGrid(fs, via) {
		t.Fatal("StuckiTwoPalette Floyd path should match FloydSteinbergDither")
	}
}

func TestStuckiMidtoneModWeight(t *testing.T) {
	if stuckiMidtoneModWeight(10) != 0 || stuckiMidtoneModWeight(250) != 0 {
		t.Fatal("extremes should be zero")
	}
	if stuckiMidtoneModWeight(130) != 1 || stuckiMidtoneModWeight(170) != 1 {
		t.Fatalf("skin/peach band should be full weight, got 130=%v 170=%v",
			stuckiMidtoneModWeight(130), stuckiMidtoneModWeight(170))
	}
	if stuckiMidtoneModWeight(50) <= 0 || stuckiMidtoneModWeight(50) >= 1 {
		t.Fatalf("ramp weight = %v", stuckiMidtoneModWeight(50))
	}
}

func TestStuckiThresholdModChangesMidtoneGradient(t *testing.T) {
	const w, h = 64, 32
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			t := float64(x) / float64(w-1)
			img.Set(x, y, color.RGBA{
				R: uint8(190 + 40*t),
				G: uint8(140 + 30*t),
				B: uint8(120 + 25*t),
				A: 255,
			})
		}
	}
	off := stuckiOptions{ThresholdMod: 0}
	on := stuckiOptions{ThresholdMod: stuckiThresholdModStrength}
	plain := StuckiDither(img, PaletteInkJoyDisplay[:], off)
	mod := StuckiDither(img, PaletteInkJoyDisplay[:], on)
	if bytesEqualGrid(plain, mod) {
		t.Fatal("threshold modulation should change midtone Stucki output")
	}
	// Sanity: still uses more than one ink on a peach gradient.
	seen := map[byte]bool{}
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			seen[mod[y][x]] = true
		}
	}
	if len(seen) < 2 {
		t.Fatalf("modulated dither collapsed to one ink: %v", seen)
	}
}

func TestNearestColorThresholdModCanDiffer(t *testing.T) {
	// Mid peach — nearest is stable; modulation should flip some (x,y) samples.
	rgb := [3]float64{210, 160, 140}
	base := nearestColor(rgb, PaletteInkJoyDisplay[:])
	flipped := 0
	for y := 0; y < 32; y++ {
		for x := 0; x < 32; x++ {
			if nearestColorThresholdMod(rgb, rgb, PaletteInkJoyDisplay[:], x, y, stuckiThresholdModStrength, nil, false, 0, 1) != base {
				flipped++
			}
		}
	}
	if flipped == 0 {
		t.Fatal("expected some threshold-mod flips on midtone peach")
	}
}

func TestStuckiPeachWeightSteepDropOff(t *testing.T) {
	peach := stuckiPeachWeight([3]float64{210, 160, 140})
	if peach < 0.7 {
		t.Fatalf("face peach weight = %v, want high", peach)
	}
	near := stuckiPeachWeight([3]float64{180, 130, 110})
	if near < 0.15 {
		t.Fatalf("near-peach weight = %v, want some blend permission", near)
	}
	gray := stuckiPeachWeight([3]float64{150, 150, 150})
	if gray > 0.25 {
		t.Fatalf("neutral gray peach weight = %v, want low", gray)
	}
	blue := stuckiPeachWeight([3]float64{120, 140, 190})
	if blue > 0.1 {
		t.Fatalf("blue peach weight = %v, want near zero", blue)
	}
}

func TestStuckiAntiRunBiasBreaksLocalDominance(t *testing.T) {
	rgb := [3]float64{210, 160, 140}
	best := nearestColor(rgb, PaletteInkJoyDisplay[:])
	out := [][]byte{
		{byte(best), byte(best), byte(best), byte(best)},
		{byte(best), byte(best), byte(best), 0},
	}
	if got := nearestColorThresholdMod(rgb, rgb, PaletteInkJoyDisplay[:], 2, 1, 0, out, false, 0, 1); got != best {
		t.Fatalf("without bias want nearest %d, got %d", best, got)
	}
	if got := nearestColorThresholdMod(rgb, rgb, PaletteInkJoyDisplay[:], 2, 1, 0, out, false, stuckiAntiRunBias, 1); got == best {
		t.Fatalf("anti-run bias should flip dominated midtone away from ink %d", best)
	}
}

func TestStuckiMaxMonoRunForcesSecond(t *testing.T) {
	rgb := [3]float64{210, 160, 140}
	best := nearestColor(rgb, PaletteInkJoyDisplay[:])
	out := [][]byte{
		{0, 0, 0, 0, 0},
		{byte(best), byte(best), byte(best), byte(best), 0},
	}
	got := nearestColorThresholdMod(rgb, rgb, PaletteInkJoyDisplay[:], 4, 1, 0, out, false, stuckiAntiRunBias, 1)
	if got == best {
		t.Fatalf("run of %d should force second-nearest, still got best %d", stuckiMaxMonoRun, best)
	}
	if stuckiScanMonoRun(out, 4, 1, best, false) < stuckiMaxMonoRun {
		t.Fatalf("fixture run length = %d, want >= %d", stuckiScanMonoRun(out, 4, 1, best, false), stuckiMaxMonoRun)
	}
}

func TestStuckiVertMonoRunForcesSecond(t *testing.T) {
	rgb := [3]float64{210, 160, 140}
	best := nearestColor(rgb, PaletteInkJoyDisplay[:])
	out := [][]byte{
		{0, 0, byte(best)},
		{0, 0, byte(best)},
		{0, 0, byte(best)},
		{0, 0, 0},
	}
	got := nearestColorThresholdMod(rgb, rgb, PaletteInkJoyDisplay[:], 2, 3, 0, out, false, stuckiAntiRunBias, 1)
	if got == best {
		t.Fatalf("vertical run of %d should force second-nearest, still got best %d", stuckiMaxMonoRun, best)
	}
}

func TestStuckiPeachGatingUsesSourceNotDiffused(t *testing.T) {
	src := [3]float64{210, 160, 140}
	diffused := [3]float64{240, 220, 40}
	best := nearestColor(diffused, PaletteInkJoyDisplay[:])
	out := [][]byte{
		{byte(best), byte(best), byte(best), byte(best)},
		{byte(best), byte(best), byte(best), byte(best), byte(best)},
	}
	// Long mono run of diffused yellow + source peach → must still break.
	got := nearestColorThresholdMod(diffused, src, PaletteInkJoyDisplay[:], 4, 1, 0, out, false, stuckiAntiRunBias, 1)
	if got == best {
		t.Fatalf("source peach should keep anti-run active despite diffused yellow, got best %d", best)
	}
}

func TestStuckiAntiRunCapsPeachBlotchRuns(t *testing.T) {
	const w, h = 80, 40
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, color.RGBA{R: 210, G: 160, B: 140, A: 255})
		}
	}
	opts := stuckiOptions{
		Serpentine: true, ThresholdMod: stuckiThresholdModStrength,
		AntiRunBias: stuckiAntiRunBias, EdgePreserve: stuckiEdgePreserve,
	}
	idx := StuckiDither(img, PaletteInkJoyDisplay[:], opts)
	maxRun := 0
	for y := 0; y < h; y++ {
		run := 1
		for x := 1; x < w; x++ {
			if idx[y][x] == idx[y][x-1] {
				run++
				if run > maxRun {
					maxRun = run
				}
			} else {
				run = 1
			}
		}
	}
	if maxRun > stuckiMaxMonoRun*4 {
		t.Fatalf("peach max mono run %d too long (cap %d)", maxRun, stuckiMaxMonoRun)
	}
}

func TestStuckiCausalInkDominance(t *testing.T) {
	out := [][]byte{
		{1, 1, 1, 2},
		{1, 1, 0, 0},
	}
	dom := stuckiCausalInkDominance(out, 2, 1, 1, 2, false)
	if dom < 0.5 {
		t.Fatalf("expected majority ink-1 dominance, got %v", dom)
	}
}

func bytesEqualGrid(a, b [][]byte) bool {
	if len(a) != len(b) {
		return false
	}
	for y := range a {
		if len(a[y]) != len(b[y]) {
			return false
		}
		for x := range a[y] {
			if a[y][x] != b[y][x] {
				return false
			}
		}
	}
	return true
}

func TestStuckiPreservesLuminanceStep(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 32, 16))
	for y := 0; y < 16; y++ {
		for x := 0; x < 32; x++ {
			v := uint8(35)
			if x >= 14 && x <= 17 {
				v = 230
			}
			img.Set(x, y, color.RGBA{v, v, v, 255})
		}
	}
	indices := StuckiDither(img, PaletteSamsungDisplay[:], stuckiOptions{
		Serpentine: true, EdgePreserve: stuckiEdgePreserve, PreDither: true,
	})
	darkIdx := nearestColor([3]float64{35, 35, 35}, PaletteSamsungDisplay[:])
	brightIdx := nearestColor([3]float64{230, 230, 230}, PaletteSamsungDisplay[:])
	if darkIdx == brightIdx {
		t.Fatal("test palette mapping collapsed dark/bright")
	}
	darkBeside := 0
	for y := 0; y < 16; y++ {
		if indices[y][13] == byte(darkIdx) {
			darkBeside++
		}
	}
	if darkBeside < 12 {
		t.Fatalf("only %d/16 pixels beside stripe stayed dark (idx %d), edge preservation weak", darkBeside, darkIdx)
	}
}

func TestPreDitherGradientWeight(t *testing.T) {
	flat := image.NewRGBA(image.Rect(0, 0, 4, 4))
	for y := 0; y < 4; y++ {
		for x := 0; x < 4; x++ {
			flat.Set(x, y, color.RGBA{180, 190, 210, 255})
		}
	}
	if w := preDitherGradientWeight(flat, 2, 2); w != 0 {
		t.Fatalf("flat region weight = %v, want 0", w)
	}

	grad := image.NewRGBA(image.Rect(0, 0, 64, 8))
	for y := 0; y < 8; y++ {
		for x := 0; x < 64; x++ {
			v := uint8(140 + x*80/63)
			grad.Set(x, y, color.RGBA{v, v, uint8(int(v) + 8), 255})
		}
	}
	if w := preDitherGradientWeight(grad, 32, 4); w <= 0 {
		t.Fatalf("smooth gradient weight = %v, want > 0", w)
	}
}

// helpers

func bytesToGrid(flat []byte, rows, cols int) [][]byte {
	grid := make([][]byte, rows)
	for y := range rows {
		grid[y] = flat[y*cols : y*cols+cols]
	}
	return grid
}

func makeGrid(rows, cols int, val byte) [][]byte {
	grid := make([][]byte, rows)
	for y := range rows {
		grid[y] = make([]byte, cols)
		for x := range cols {
			grid[y][x] = val
		}
	}
	return grid
}

func abs(x int) int {
	if x < 0 {
		return -x
	}
	return x
}
