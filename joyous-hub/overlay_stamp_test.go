package main

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// stampTestMutator draws a white block with a black border (the outline
// overlay's marks) plus a faint grey wash (a soft shadow), all within rect.
func stampTestMutator(rect image.Rectangle) overlayFrameMutator {
	return func(img image.Image, _ bool) (image.Image, error) {
		dst := asRGBA(img)
		for y := rect.Min.Y; y < rect.Max.Y; y++ {
			for x := rect.Min.X; x < rect.Max.X; x++ {
				switch {
				case x == rect.Min.X || x == rect.Max.X-1 || y == rect.Min.Y || y == rect.Max.Y-1:
					dst.Set(x, y, color.RGBA{0, 0, 0, 255})
				case x < rect.Min.X+rect.Dx()/2:
					dst.Set(x, y, color.RGBA{255, 255, 255, 255})
				default:
					c := dst.RGBAAt(x, y) // soft shadow: darken a little
					dst.SetRGBA(x, y, color.RGBA{c.R * 9 / 10, c.G * 9 / 10, c.B * 9 / 10, 255})
				}
			}
		}
		return dst, nil
	}
}

func testCleanBin() []byte {
	hi := make([][]byte, frameH)
	lo := make([][]byte, frameH)
	for y := range hi {
		hi[y], lo[y] = make([]byte, frameW), make([]byte, frameW)
		for x := range hi[y] {
			hi[y][x] = hiBytes[(x/7+y/5)%len(hiBytes)]
			lo[y][x] = byte((x*3 + y) % 249)
		}
	}
	return ToBin(hi, lo)
}

// The overlay lands only as black/white ink inside its marks; everything else
// (other pixels' inks, every pixel's transition byte) is untouched.
func TestStampOverlayOnBin(t *testing.T) {
	clean := testCleanBin()
	rect := image.Rect(100, 900, 400, 1100)
	pal := standardColorPipeline().InkJoyDisplay
	out, err := stampOverlayOnBin(clean, pal[:], false, stampTestMutator(rect))
	if err != nil {
		t.Fatal(err)
	}
	hiC, loC := FromBin(clean, frameW, frameH)
	hiO, loO := FromBin(out, frameW, frameH)
	black, white := hiBytes[0], hiBytes[1]
	changed := 0
	for y := range hiC {
		for x := range hiC[y] {
			if loO[y][x] != loC[y][x] {
				t.Fatalf("transition byte changed at %d,%d", x, y)
			}
			in := image.Pt(x, y).In(rect)
			if !in && hiO[y][x] != hiC[y][x] {
				t.Fatalf("ink outside the overlay changed at %d,%d", x, y)
			}
			if hiO[y][x] != hiC[y][x] {
				changed++
				if hiO[y][x] != black && hiO[y][x] != white {
					t.Fatalf("overlay pixel %d,%d became ink %#x, not black or white", x, y, hiO[y][x])
				}
			}
		}
	}
	if hiO[1000][150] != white || hiO[900][200] != black {
		t.Fatalf("white fill / black border not stamped: %#x %#x", hiO[1000][150], hiO[900][200])
	}
	if changed == 0 {
		t.Fatal("overlay stamped nothing")
	}
}

func storeTestPhoto(t *testing.T, s *ImageStore) string {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 320, 240))
	for y := 0; y < 240; y++ {
		for x := 0; x < 320; x++ {
			img.Set(x, y, color.RGBA{uint8(x * 255 / 320), uint8(y * 255 / 240), 128, 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	id, err := s.Store(&buf, "photo.png")
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// The 10" overlay path stamps the cached clean render: no per-overlay file is
// cached, the clean render is stored compressed and still reads back, and the
// composite differs from it only where the overlay drew.
func TestServeBinOverlayStampsCleanRender(t *testing.T) {
	s := NewImageStore(t.TempDir())
	id := storeTestPhoto(t, s)
	rect := image.Rect(100, 900, 400, 1100)
	out, err := s.ServeBinOrientationOverlayForDevice(id, false, "abc123def0", stampTestMutator(rect), nil, "", "", false)
	if err != nil {
		t.Fatal(err)
	}
	clean, err := s.ServeBinOrientation(id, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(out) != len(clean) || bytes.Equal(out, clean) {
		t.Fatal("composite is not the clean render with an overlay")
	}
	hiC, loC := FromBin(clean, frameW, frameH)
	hiO, loO := FromBin(out, frameW, frameH)
	for y := range hiC {
		for x := range hiC[y] {
			if loO[y][x] != loC[y][x] || (!image.Pt(x, y).In(rect) && hiO[y][x] != hiC[y][x]) {
				t.Fatalf("composite differs from the clean render outside the overlay at %d,%d", x, y)
			}
		}
	}
	entries, _ := os.ReadDir(s.cacheDir())
	for _, e := range entries {
		if strings.Contains(e.Name(), "~") {
			t.Fatalf("per-overlay file cached: %s", e.Name())
		}
		if strings.HasSuffix(e.Name(), ".bin") {
			b, _ := os.ReadFile(filepath.Join(s.cacheDir(), e.Name()))
			if !isInkJoy10IJI3(b) || len(b) >= frameW*frameH*2 {
				t.Fatalf("clean render %s not stored compressed (%d bytes)", e.Name(), len(b))
			}
		}
	}
}

func TestRemoveOverlayComposites(t *testing.T) {
	s := NewImageStore(t.TempDir())
	os.MkdirAll(s.cacheDir(), 0o755)
	keep := []string{"0123456789abcdef.bin", "0123456789abcdef.bin~dev-D0CF13EF4080.portrait", "0123456789abcdef.ij28-0011223344556677"}
	drop := []string{"0123456789abcdef~c86a760c35.bin", "0123456789abcdef~6be9e01be2.bin~dev-D0CF13EF4080", "0123456789abcdef~f7b4b55341.bin.portrait"}
	for _, n := range append(keep, drop...) {
		os.WriteFile(filepath.Join(s.cacheDir(), n), []byte("x"), 0o644)
	}
	n, err := s.RemoveOverlayComposites()
	if err != nil || n != len(drop) {
		t.Fatalf("removed %d, err %v", n, err)
	}
	for _, k := range keep {
		if _, err := os.Stat(filepath.Join(s.cacheDir(), k)); err != nil {
			t.Fatalf("removed a clean render: %s", k)
		}
	}
}

// Each frame keeps its newest plays; waveform files are never pruned.
func TestPrunePlays(t *testing.T) {
	c := NewInkJoyCache(t.TempDir())
	const mac = "D0CF13EF4080"
	if err := c.SaveExt(mac, "wf-T10A01", wfCacheExt, []byte("wf")); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(c.dir, inkjoyMACDir(mac))
	base := time.Now().Add(-time.Hour)
	var names []string
	for i := range playCacheKeep + 3 {
		name := string(rune('a'+i)) + "~tok"
		if err := c.Save(mac, name, []byte{byte(i)}); err != nil {
			t.Fatal(err)
		}
		mod := base.Add(time.Duration(i) * time.Minute)
		os.Chtimes(filepath.Join(dir, name+".bin"), mod, mod)
		names = append(names, name)
	}
	c.PruneAllPlays()
	for i, name := range names {
		_, err := os.Stat(filepath.Join(dir, name+".bin"))
		if want := i >= len(names)-playCacheKeep; (err == nil) != want {
			t.Fatalf("play %s present=%v, want %v", name, err == nil, want)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "wf-T10A01"+wfCacheExt)); err != nil {
		t.Fatal("waveform file pruned")
	}
}

// A token's composite is read from the play file the frame downloaded.
func TestOverlaidBinReadsPlayFile(t *testing.T) {
	dir := t.TempDir()
	s := NewImageStore(dir)
	bin := testCleanBin()
	wrapped, err := writeInkJoy10IJI3(bin)
	if err != nil {
		t.Fatal(err)
	}
	c := NewInkJoyCache(dir)
	if err := c.SaveExt("D0CF13EF4080", inkjoyAlbumCacheName("0123456789abcdef", "c86a760c35", true), ".bin", wrapped); err != nil {
		t.Fatal(err)
	}
	got, err := s.overlaidBin("0123456789abcdef", "c86a760c35", true)
	if err != nil || !bytes.Equal(got, bin) {
		t.Fatalf("overlaidBin: %d bytes, err %v", len(got), err)
	}
	if _, err := s.overlaidBin("*", "*", false); err == nil {
		t.Fatal("glob characters accepted")
	}
}
