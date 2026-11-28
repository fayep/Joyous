package main

import (
	"bytes"
	"image"
	"image/png"
	"net/http/httptest"
	"testing"

	"joyous-hub/inkjoybridge"
)

// One swatch per palette ink, at the panel's size in its hanging orientation.
func TestInkJoyCalibrationChartFollowsPalette(t *testing.T) {
	ten := &Device{ID: "AABBCCDDEE10", Type: DeviceTypeInkJoy, HardwareModel: inkjoybridge.HardwareModelInkJoy10}
	tenPortrait := *ten
	tenPortrait.Portrait = true
	big := &Device{ID: "AABBCCDDEE28", Type: DeviceTypeInkJoy, HardwareModel: inkjoybridge.HardwareModelInkJoy28, Panel: "28.5"}
	bigPortrait := *big
	bigPortrait.Portrait = true

	for _, tc := range []struct {
		dev  *Device
		w, h int
	}{
		{ten, frameW, frameH},
		{&tenPortrait, frameH, frameW},
		{big, ij28H, ij28W},
		{&bigPortrait, ij28W, ij28H},
	} {
		name, data, err := inkjoyCalibrationChart(tc.dev)
		if err != nil {
			t.Fatal(err)
		}
		if !isFlatCalibrationName(name) {
			t.Fatalf("%q is not recognised as a flat calibration chart", name)
		}
		img, err := png.Decode(bytes.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		if b := img.Bounds(); b.Dx() != tc.w || b.Dy() != tc.h {
			t.Fatalf("portrait=%t: chart %dx%d, want %dx%d", tc.dev.Portrait, b.Dx(), b.Dy(), tc.w, tc.h)
		}
		assertEveryInkHasABar(t, img, len(tc.dev.InkNames()))
	}
}

// assertEveryInkHasABar snaps the chart to the 8-ink P1 palette and checks
// each of the first n inks covers a large flat area (a whole bar).
func assertEveryInkHasABar(t *testing.T, img image.Image, n int) {
	t.Helper()
	idx := snapToPaletteIndices(img, paletteInkJoy8Send[:])
	counts := make([]int, len(paletteInkJoy8Send))
	for _, row := range idx {
		for _, v := range row {
			counts[v]++
		}
	}
	b := img.Bounds()
	minBar := b.Dx() * b.Dy() / (n * 2)
	for i := range n {
		if counts[i] < minBar {
			t.Fatalf("ink %d (%s) covers %d px, want a bar of at least %d", i, inkNames8[i], counts[i], minBar)
		}
	}
}

func TestCalibrationPNGHandlerPerDevice(t *testing.T) {
	h := buildTestHub(t)
	const big = "AABBCCDDEE28"
	h.devices.MarkConnected(big)
	h.devices.UpdateLogin(big, inkjoybridge.LoginInfo{HardwareModel: inkjoybridge.HardwareModelInkJoy28, Panel: "28.5"})

	rec := httptest.NewRecorder()
	h.handleCalibrationPNG(rec, httptest.NewRequest("GET", "/api/calibration/inkjoy?device="+big, nil), "inkjoy")
	if rec.Code != 200 {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
	img, err := png.Decode(rec.Body)
	if err != nil {
		t.Fatal(err)
	}
	if b := img.Bounds(); b.Dx()*b.Dy() != ij28W*ij28H {
		t.Fatalf("preview %v is not the 28.5\" panel size", b)
	}
}

// The 28.5" encoder snaps a flat chart to exact inks instead of dithering it,
// so every ink's bar reaches the panel.
func TestInkJoy28FlatChartSnapsToEveryInk(t *testing.T) {
	store := NewImageStore(t.TempDir())
	dev := &Device{ID: "AABBCCDDEE28", Type: DeviceTypeInkJoy, HardwareModel: inkjoybridge.HardwareModelInkJoy28, Portrait: true}
	id, err := store.ensureInkJoyCalibrationChartID(dev)
	if err != nil {
		t.Fatal(err)
	}
	r, err := store.inkjoy28Render(id, true, nil)
	if err != nil {
		t.Fatal(err)
	}
	counts := make([]int, 8)
	for _, row := range r.idx {
		for _, v := range row {
			counts[v]++
		}
	}
	for i, c := range counts {
		if c < ij28W*ij28H/16 {
			t.Fatalf("ink %d (%s) covers %d px on the panel, want a whole bar", i, inkNames8[i], c)
		}
	}
}

// The 10" encodes the generated 3x2 chart with every ink's swatch intact, in
// both hanging orientations.
func TestInkJoy10GridChartSnapsToEveryInk(t *testing.T) {
	for _, portrait := range []bool{false, true} {
		store := NewImageStore(t.TempDir())
		dev := &Device{ID: "AABBCCDDEE10", Type: DeviceTypeInkJoy, HardwareModel: inkjoybridge.HardwareModelInkJoy10, Portrait: portrait}
		id, err := store.ensureInkJoyCalibrationChartID(dev)
		if err != nil {
			t.Fatal(err)
		}
		bin, err := store.ServeBinOrientationForDevice(id, portrait, nil, dev.ID, "", false)
		if err != nil {
			t.Fatal(err)
		}
		hi, _ := FromBin(bin, frameW, frameH)
		counts := map[byte]int{}
		for _, row := range hi {
			for _, v := range row {
				counts[v]++
			}
		}
		for i, code := range hiBytes {
			if counts[code] < frameW*frameH/12 {
				t.Fatalf("portrait=%t: ink %d (%s) covers %d px, want a whole swatch", portrait, i, colorNames[i], counts[code])
			}
		}
	}
}

// The Samsung chart is a 3x2 grid at the frame's profile size, landscape or
// portrait, with every ink's swatch in its exact P1 colour.
func TestSamsungCalibrationChartIsGrid(t *testing.T) {
	for _, sz := range [][2]int{{samsungW, samsungH}, {samsungH, samsungW}} {
		data, err := samsungCalibrationPNG(sz[0], sz[1])
		if err != nil {
			t.Fatal(err)
		}
		img, err := png.Decode(bytes.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		if b := img.Bounds(); b.Dx() != sz[0] || b.Dy() != sz[1] {
			t.Fatalf("chart %v, want %dx%d", b, sz[0], sz[1])
		}
		idx := snapToPaletteIndices(img, PaletteSamsungSend[:])
		counts := make([]int, len(PaletteSamsungSend))
		for _, row := range idx {
			for _, v := range row {
				counts[v]++
			}
		}
		for i, c := range counts {
			if c < sz[0]*sz[1]/12 {
				t.Fatalf("%dx%d: ink %d (%s) covers %d px, want a whole swatch", sz[0], sz[1], i, colorNames[i], c)
			}
		}
	}
}
