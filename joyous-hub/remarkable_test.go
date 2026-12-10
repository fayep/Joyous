package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"joyous-hub/protocol"
)

// gradientPhoto is a w×h photo with hue across and lightness down, so a
// dither of it uses most inks.
func gradientPhoto(w, h int) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			r := uint8(255 * x / w)
			g := uint8(255 * y / h)
			b := uint8(255 - 255*x/w)
			img.SetRGBA(x, y, color.RGBA{r, g, b, 255})
		}
	}
	return img
}

// remarkableCorners is the set of RGB values the Paper Pro shows undithered.
func remarkableCorners() map[[3]uint8]int {
	m := map[[3]uint8]int{}
	for i, c := range paletteRemarkableSend {
		m[[3]uint8{uint8(c[0]), uint8(c[1]), uint8(c[2])}] = i
	}
	return m
}

// decodeRemarkablePNG checks the size and that every pixel is an RGB-cube
// corner, and returns how often each ink was used.
func decodeRemarkablePNG(t *testing.T, data []byte) [8]int {
	t.Helper()
	img, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	if b := img.Bounds(); b.Dx() != remarkableW || b.Dy() != remarkableH {
		t.Fatalf("PNG is %dx%d, want %dx%d", b.Dx(), b.Dy(), remarkableW, remarkableH)
	}
	corners := remarkableCorners()
	var counts [8]int
	for y := range remarkableH {
		for x := range remarkableW {
			r, g, b, a := img.At(x, y).RGBA()
			px := [3]uint8{uint8(r >> 8), uint8(g >> 8), uint8(b >> 8)}
			i, ok := corners[px]
			if !ok || a != 0xffff {
				t.Fatalf("pixel (%d,%d) = %v alpha %d: not one of the 8 RGB-cube corners", x, y, px, a>>8)
			}
			counts[i]++
		}
	}
	return counts
}

// The panel re-dithers any colour that isn't a cube corner, so the PNG must
// hold nothing else.
func TestRemarkablePNGHoldsOnlyCubeCorners(t *testing.T) {
	meta := ImageMeta{Crops: map[string]CropRect{"3:4": {X: 0.1, Y: 0, W: 0.6, H: 1}}}
	data, err := encodeRemarkable(gradientPhoto(800, 600), meta, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	counts := decodeRemarkablePNG(t, data)
	used := 0
	for _, n := range counts {
		if n > 0 {
			used++
		}
	}
	if used < 5 {
		t.Fatalf("a colour gradient used only %d inks: %v", used, counts)
	}
}

// The two palettes line up index for index, and the device names that many inks.
func TestRemarkablePalettes(t *testing.T) {
	if len(paletteRemarkableDisplay) != 8 || len(paletteRemarkableSend) != 8 || len(remarkableInkNames) != 8 {
		t.Fatalf("display %d, send %d, names %d inks", len(paletteRemarkableDisplay), len(paletteRemarkableSend), len(remarkableInkNames))
	}
	want := []string{"black", "white", "yellow", "red", "blue", "green", "cyan", "magenta"}
	if !slices.Equal(remarkableInkNames, want) {
		t.Fatalf("ink names %v, want %v", remarkableInkNames, want)
	}
	d := Device{Type: DeviceTypeRemarkable}
	if !slices.Equal(d.InkNames(), want) {
		t.Fatalf("device ink names %v", d.InkNames())
	}
	if len(colorNames) != 6 {
		t.Fatalf("shared colorNames changed: %v", colorNames)
	}
	for i, c := range paletteRemarkableSend {
		for _, v := range c {
			if v != 0 && v != 255 {
				t.Fatalf("send colour %d = %v is not a cube corner", i, c)
			}
		}
	}
	eight := make([]PaletteRGB, 8)
	for i := range eight {
		eight[i] = PaletteRGB{i, i, i}
	}
	if got := remarkablePalette(eight); got[7] != [3]float64{7, 7, 7} {
		t.Fatalf("8-ink override not used: %v", got)
	}
	for _, o := range [][]PaletteRGB{nil, eight[:6]} {
		if got := remarkablePalette(o); &got[0] != &paletteRemarkableDisplay[0] {
			t.Fatalf("%d-ink override should keep the measured palette", len(o))
		}
	}
}

// The 3:4 crop wins; a 4:3-only photo goes on landscape; with neither the
// photo's own shape decides.
func TestRemarkableOrientation(t *testing.T) {
	tall, wide := gradientPhoto(300, 400), gradientPhoto(400, 300)
	c34 := CropRect{X: 0, Y: 0, W: 0.5, H: 1}
	c43 := CropRect{X: 0, Y: 0, W: 1, H: 0.5}
	for _, tc := range []struct {
		name     string
		img      image.Image
		crops    map[string]CropRect
		hasCrop  bool
		portrait bool
	}{
		{"both crops", wide, map[string]CropRect{"3:4": c34, "4:3": c43}, true, true},
		{"3:4 only", wide, map[string]CropRect{"3:4": c34}, true, true},
		{"4:3 only", tall, map[string]CropRect{"4:3": c43}, true, false},
		{"16:9 only, wide photo", wide, map[string]CropRect{"16:9": c43}, false, false},
		{"none, tall photo", tall, nil, false, true},
		{"empty 3:4 crop ignored", wide, map[string]CropRect{"3:4": {}}, false, false},
	} {
		crop, hasCrop, portrait := remarkableOrientation(tc.img, tc.crops)
		if hasCrop != tc.hasCrop || portrait != tc.portrait {
			t.Errorf("%s: hasCrop=%v portrait=%v, want %v %v", tc.name, hasCrop, portrait, tc.hasCrop, tc.portrait)
		}
		if tc.name == "both crops" && crop != c34 {
			t.Errorf("both crops: used %v, want the 3:4 crop", crop)
		}
	}
}

// A landscape photo is rotated 90° CCW onto the portrait panel: its right
// edge ends up at the top. The overlay sees it upright, before the rotation.
func TestRemarkableLandscapeRotatesOntoPanel(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 400, 300))
	for y := range 300 {
		for x := range 400 {
			c := color.RGBA{255, 0, 0, 255} // left half red
			if x >= 200 {
				c = color.RGBA{0, 0, 255, 255} // right half blue
			}
			img.SetRGBA(x, y, c)
		}
	}
	meta := ImageMeta{Crops: map[string]CropRect{"4:3": {X: 0, Y: 0, W: 1, H: 1}}}
	var sawW, sawH int
	var sawPortrait bool
	panel := remarkablePanelImage(img, meta, func(m image.Image, portrait bool) image.Image {
		sawW, sawH, sawPortrait = m.Bounds().Dx(), m.Bounds().Dy(), portrait
		return m
	})
	if sawW != remarkableH || sawH != remarkableW || sawPortrait {
		t.Fatalf("overlay saw %dx%d portrait=%v, want an upright %dx%d landscape", sawW, sawH, sawPortrait, remarkableH, remarkableW)
	}
	if b := panel.Bounds(); b.Dx() != remarkableW || b.Dy() != remarkableH {
		t.Fatalf("panel %dx%d", b.Dx(), b.Dy())
	}
	top := color.RGBAModel.Convert(panel.At(remarkableW/2, 10)).(color.RGBA)
	bottom := color.RGBAModel.Convert(panel.At(remarkableW/2, remarkableH-10)).(color.RGBA)
	if top.B < 200 || bottom.R < 200 {
		t.Fatalf("top %v bottom %v: want blue (photo's right) on top, red at the bottom", top, bottom)
	}
}

// A flat-RGB calibration image goes through undithered, each pixel to the
// nearest cube corner.
func TestRemarkableFlatRGBSnaps(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, remarkableW, remarkableH))
	for y := range remarkableH {
		for x := range remarkableW {
			c := color.RGBA{250, 10, 240, 255} // near magenta
			if y < remarkableH/2 {
				c = color.RGBA{5, 250, 250, 255} // near cyan
			}
			img.SetRGBA(x, y, c)
		}
	}
	data, err := encodeRemarkable(img, ImageMeta{FlatRGB: true}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	counts := decodeRemarkablePNG(t, data)
	if half := remarkableW * remarkableH / 2; counts[6] != half || counts[7] != half {
		t.Fatalf("ink use %v, want half cyan (6), half magenta (7)", counts)
	}
}

// The bridge fetches the original and crops from the hub, applies the
// device's override and returns the panel PNG.
func TestBridgeEncodeRemarkable(t *testing.T) {
	var src bytes.Buffer
	if err := png.Encode(&src, gradientPhoto(400, 300)); err != nil {
		t.Fatal(err)
	}
	hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/images/img1":
			json.NewEncoder(w).Encode(ImageMeta{ID: "img1", Name: "photo.png"})
		case "/images/img1/original":
			w.Write(src.Bytes())
		default:
			http.NotFound(w, r)
		}
	}))
	defer hub.Close()
	override := make([]protocol.RGB, 8)
	for i, c := range paletteRemarkableDisplay {
		override[i] = protocol.RGB{int(c[0]), int(c[1]), int(c[2])}
	}
	data, err := bridgeEncodeRemarkable(context.Background(), protocol.SendImageBody{
		ImageID:       "img1",
		HubBaseURL:    hub.URL,
		Crops:         map[string]protocol.CropRect{"4:3": {X: 0, Y: 0, W: 1, H: 1}},
		ColorOverride: override,
	})
	if err != nil {
		t.Fatal(err)
	}
	decodeRemarkablePNG(t, data)
}

func TestValidRemarkableHost(t *testing.T) {
	for _, h := range []string{"remarkable.lan", "remarkable", "192.168.50.162", "fe80::1", "rm-pro.local"} {
		if err := validRemarkableHost(h); err != nil {
			t.Errorf("%q rejected: %v", h, err)
		}
	}
	for _, h := range []string{"", "-oProxyCommand=sh", "root@remarkable.lan", "host name", "a;rm -rf /", "host/x", ".lan", "remarkable.lan:22 x"} {
		if err := validRemarkableHost(h); err == nil {
			t.Errorf("%q accepted", h)
		}
	}
}

func TestRemarkableTabletStore(t *testing.T) {
	dir := t.TempDir()
	s := NewRemarkableTabletStore(dir)
	if err := s.Load(); err != nil {
		t.Fatal(err)
	}
	a, err := s.Add("", "")
	if err != nil {
		t.Fatal(err)
	}
	if a.Host != remarkableDefaultHost || a.Name != remarkableDefaultHost || !strings.HasPrefix(a.ID, "remarkable-") {
		t.Fatalf("default tablet %+v", a)
	}
	if _, err := s.Add("again", "REMARKABLE.lan"); err == nil {
		t.Fatal("the same host was added twice")
	}
	if _, err := s.Add("bad", "-oProxyCommand=sh"); err == nil {
		t.Fatal("an option-like host was accepted")
	}
	b, err := s.Add("Study", "192.168.50.162")
	if err != nil {
		t.Fatal(err)
	}

	again := NewRemarkableTabletStore(dir)
	if err := again.Load(); err != nil {
		t.Fatal(err)
	}
	if got := again.List(); len(got) != 2 || got[0].Name != "remarkable.lan" || got[1] != b {
		t.Fatalf("reloaded %+v", got)
	}
	if ok, err := again.Remove(a.ID); !ok || err != nil {
		t.Fatalf("remove: %v %v", ok, err)
	}
	if ok, _ := again.Remove(a.ID); ok {
		t.Fatal("removed twice")
	}
	if _, ok := again.Get(a.ID); ok {
		t.Fatal("removed tablet still there")
	}
}

type recordedCmd struct {
	name string
	args []string
}

// Delivery is scp to a .part name, then one ssh mv into place, with no
// password prompt possible.
func TestRemarkableSSHDeliver(t *testing.T) {
	var cmds []recordedCmd
	var copied []byte
	r := &remarkableSSH{Identity: "/keys/id_ed25519", run: func(ctx context.Context, name string, args ...string) ([]byte, error) {
		cmds = append(cmds, recordedCmd{name, args})
		if name == "scp" {
			var err error
			copied, err = readFileArg(args)
			if err != nil {
				return nil, err
			}
		}
		return nil, nil
	}}
	if err := r.Deliver(context.Background(), "remarkable.lan", remarkablePowerOffScreen, []byte("png bytes")); err != nil {
		t.Fatal(err)
	}
	if len(cmds) != 2 || cmds[0].name != "scp" || cmds[1].name != "ssh" {
		t.Fatalf("commands %+v, want scp then ssh", cmds)
	}
	if string(copied) != "png bytes" {
		t.Fatalf("scp copied %q", copied)
	}
	for _, c := range cmds {
		joined := strings.Join(c.args, " ")
		for _, want := range []string{"BatchMode=yes", "StrictHostKeyChecking=accept-new", "-i /keys/id_ed25519", " -- "} {
			if !strings.Contains(joined, want) {
				t.Errorf("%s %s: missing %q", c.name, joined, want)
			}
		}
	}
	scpArgs, sshArgs := cmds[0].args, cmds[1].args
	if got := scpArgs[len(scpArgs)-1]; got != "root@remarkable.lan:/home/root/.rm-print/screens/poweroff.png.part" {
		t.Fatalf("scp target %q", got)
	}
	if got := sshArgs[len(sshArgs)-2:]; got[0] != "root@remarkable.lan" ||
		got[1] != "mv -f '/home/root/.rm-print/screens/poweroff.png.part' '/home/root/.rm-print/screens/poweroff.png'" {
		t.Fatalf("ssh %q", got)
	}

	// A failed copy never renames.
	cmds = nil
	r.run = func(ctx context.Context, name string, args ...string) ([]byte, error) {
		cmds = append(cmds, recordedCmd{name, args})
		return []byte("Permission denied (publickey)."), errors.New("exit status 255")
	}
	err := r.Deliver(context.Background(), "remarkable.lan", remarkablePowerOffScreen, []byte("x"))
	if err == nil || !strings.Contains(err.Error(), "Permission denied") || len(cmds) != 1 {
		t.Fatalf("err %v after %d commands", err, len(cmds))
	}
	if err := r.Deliver(context.Background(), "-oProxyCommand=sh", remarkablePowerOffScreen, []byte("x")); err == nil {
		t.Fatal("delivered to an option-like host")
	}
	if err := r.Deliver(context.Background(), "remarkable.lan", "../../etc/passwd", []byte("x")); err == nil {
		t.Fatal("delivered to an unknown screen name")
	}

	// The sleep target replaces suspended.png the same way.
	cmds = nil
	r.run = func(ctx context.Context, name string, args ...string) ([]byte, error) {
		cmds = append(cmds, recordedCmd{name, args})
		return nil, nil
	}
	if err := r.Deliver(context.Background(), "remarkable.lan", remarkableSleepScreen, []byte("x")); err != nil {
		t.Fatal(err)
	}
	if got := cmds[1].args[len(cmds[1].args)-1]; got != "mv -f '/home/root/.rm-print/screens/suspended.png.part' '/home/root/.rm-print/screens/suspended.png'" {
		t.Fatalf("sleep ssh %q", got)
	}
}

// Each tablet is a power-off target (its own ID) and a sleep target.
func TestRemarkableTarget(t *testing.T) {
	for _, c := range []struct{ id, tablet, screen string }{
		{"remarkable-018a1341", "remarkable-018a1341", remarkablePowerOffScreen},
		{remarkableSleepID("remarkable-018a1341"), "remarkable-018a1341", remarkableSleepScreen},
		{"D0CF13EF4080", "D0CF13EF4080", remarkablePowerOffScreen},
		{"samsung:B0F2F657D5CD-sleep", "samsung:B0F2F657D5CD-sleep", remarkablePowerOffScreen},
	} {
		tablet, screen := remarkableTarget(c.id)
		if tablet != c.tablet || screen != c.screen {
			t.Errorf("remarkableTarget(%q) = %q, %q", c.id, tablet, screen)
		}
	}
}

// A tablet's two targets share one colour override, stored under the
// tablet's own ID whichever target it is set through.
func TestRemarkableTargetsShareColorOverride(t *testing.T) {
	dir := t.TempDir()
	reg := NewDeviceRegistry(dir)
	if err := reg.OwnColorOverrides(); err != nil {
		t.Fatal(err)
	}
	const tablet = "remarkable-018a1341"
	sleep := remarkableSleepID(tablet)
	reg.SyncBridgeDevices("remarkable", []protocol.BridgeDevice{
		{ID: tablet, Type: protocol.KindRemarkable},
		{ID: sleep, Type: protocol.KindRemarkable},
	})
	pal := make([]PaletteRGB, len(paletteRemarkableDisplay))
	for i := range pal {
		pal[i] = PaletteRGB{i * 10, i * 20, i * 30}
	}
	if ok, err := reg.SetColorOverride(sleep, pal); !ok || err != nil {
		t.Fatalf("set via sleep target: %v %v", ok, err)
	}
	if !slices.Equal(reg.ColorOverride(tablet), pal) || !slices.Equal(reg.ColorOverride(sleep), pal) {
		t.Fatal("targets don't share the override")
	}
	b, _ := os.ReadFile(filepath.Join(dir, colorOverridesFile))
	if strings.Contains(string(b), sleep) || !strings.Contains(string(b), tablet) {
		t.Fatalf("override stored as %s", b)
	}
}

// readFileArg reads the local file scp was given (the argument after "--").
func readFileArg(args []string) ([]byte, error) {
	i := slices.Index(args, "--")
	if i < 0 || i+1 >= len(args) {
		return nil, errors.New("no file argument")
	}
	return os.ReadFile(args[i+1])
}

// The colour panel offers the Paper Pro's 8 inks, prefilled from its
// measured palette, and takes an 8-ink override only.
func TestRemarkableDeviceColor(t *testing.T) {
	h := buildTestHub(t)
	h.devices.SyncBridgeDevices(protocol.KindRemarkable, []protocol.BridgeDevice{{
		ID: "remarkable-1", Type: protocol.KindRemarkable, Name: "Paper Pro", IP: "remarkable.lan",
	}})
	names, def, _ := getDeviceColor(t, h, "remarkable-1")
	if len(names) != 8 || len(def) != 8 {
		t.Fatalf("names %v default %v", names, def)
	}
	for i, c := range def {
		if want := paletteRemarkableDisplay[i]; float64(c[0]) != want[0] || float64(c[1]) != want[1] || float64(c[2]) != want[2] {
			t.Fatalf("default[%d] = %v, want %v", i, c, want)
		}
	}
	if rec := putDeviceColor(h, "remarkable-1", paletteJSON(6)); rec.Code != 400 {
		t.Fatalf("6-ink override = %d, want 400", rec.Code)
	}
	if rec := putDeviceColor(h, "remarkable-1", paletteJSON(8)); rec.Code != 200 {
		t.Fatalf("8-ink override = %d %s", rec.Code, rec.Body.String())
	}
}

// A key chosen on the page is used by the very next command, alone.
func TestRemarkableSSHSetIdentity(t *testing.T) {
	var last []string
	r := &remarkableSSH{run: func(ctx context.Context, name string, args ...string) ([]byte, error) {
		last = args
		return nil, nil
	}}
	if err := r.Check(context.Background(), "remarkable.lan"); err != nil {
		t.Fatal(err)
	}
	if joined := strings.Join(last, " "); strings.Contains(joined, "-i ") || strings.Contains(joined, "IdentitiesOnly") {
		t.Fatalf("no key chosen, but: %s", joined)
	}
	r.SetIdentity("/keys/joyous_ed25519")
	if err := r.Check(context.Background(), "remarkable.lan"); err != nil {
		t.Fatal(err)
	}
	if joined := strings.Join(last, " "); !strings.Contains(joined, "-i /keys/joyous_ed25519 -o IdentitiesOnly=yes") {
		t.Fatalf("chosen key not used: %s", joined)
	}
}

// Key pairs in ~/.ssh are offered with their type; lone files are not.
func TestRemarkableSSHKeys(t *testing.T) {
	dir := t.TempDir()
	write := func(name, data string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("id_rsa", "x")
	write("id_rsa.pub", "ssh-rsa AAAA faye@M1ni\n")
	write("joyous_ed25519", "x")
	write("joyous_ed25519.pub", "ssh-ed25519 AAAA joyous bridge\n")
	write("orphan.pub", "ssh-ed25519 AAAA nobody\n")
	write("known_hosts", "x")
	keys := remarkableSSHKeys(dir)
	if len(keys) != 2 || keys[0].Name != "id_rsa" || keys[0].Type != "ssh-rsa" ||
		keys[1].Name != "joyous_ed25519" || keys[1].Type != "ssh-ed25519" || keys[1].Comment != "joyous bridge" {
		t.Fatalf("keys %+v", keys)
	}
	if err := validRemarkableIdentity(keys[1].Path); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"relative/key", filepath.Join(dir, "missing"), dir} {
		if validRemarkableIdentity(bad) == nil {
			t.Errorf("accepted %q", bad)
		}
	}
	if validRemarkableIdentity("") != nil {
		t.Error("refused ssh's defaults")
	}
}

// The chosen key is kept, including a choice of ssh's defaults over the
// config file's key.
func TestRemarkableSettingsPersist(t *testing.T) {
	dir := t.TempDir()
	st, err := loadRemarkableSettings(dir)
	if err != nil || st.SSHIdentity != nil {
		t.Fatalf("fresh settings %+v %v", st, err)
	}
	empty := ""
	if err := saveRemarkableSettings(dir, remarkableSettings{SSHIdentity: &empty}); err != nil {
		t.Fatal(err)
	}
	st, err = loadRemarkableSettings(dir)
	if err != nil || st.SSHIdentity == nil || *st.SSHIdentity != "" {
		t.Fatalf("reloaded %+v %v", st, err)
	}
}

// The overlay is laid out for the way the photo is shown: its box sits
// bottom-left of the upright photo and runs across it, portrait or landscape.
func TestRemarkableOverlayFollowsPhotoOrientation(t *testing.T) {
	weather := WeatherSnapshot{
		TempC: 20, Condition: "Clear", City: "Testville",
		DisplayDate: time.Date(2026, 6, 20, 12, 0, 0, 0, time.UTC),
		Temperature: OverlayTemperature{Current: 20, Min: 14, Max: 22},
	}
	overlay := remarkableOverlay(defaultOverlayConfig(), weather, "")
	for _, tc := range []struct {
		name     string
		w, h     int
		portrait bool
	}{
		{"portrait", remarkableW, remarkableH, true},
		{"landscape", remarkableH, remarkableW, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src := image.NewRGBA(image.Rect(0, 0, tc.w, tc.h))
			for i := range src.Pix {
				src.Pix[i] = 0xC0
			}
			out := overlay(src, tc.portrait)
			minX, minY, maxX, maxY := tc.w, tc.h, -1, -1
			for y := 0; y < tc.h; y++ {
				for x := 0; x < tc.w; x++ {
					if !similarColor(out.At(x, y), src.At(x, y)) {
						minX, minY = min(minX, x), min(minY, y)
						maxX, maxY = max(maxX, x), max(maxY, y)
					}
				}
			}
			if maxX < 0 {
				t.Fatal("no overlay drawn")
			}
			if maxX >= tc.w/2 || minY <= tc.h/2 {
				t.Fatalf("overlay at (%d,%d)-(%d,%d), want the bottom-left of %dx%d", minX, minY, maxX, maxY, tc.w, tc.h)
			}
			if maxX-minX <= maxY-minY {
				t.Fatalf("overlay %dx%d runs up the photo, not across it", maxX-minX+1, maxY-minY+1)
			}
		})
	}
}
