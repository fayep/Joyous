package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

var testOverride = []PaletteRGB{{57, 41, 54}, {154, 163, 160}, {164, 155, 43}, {118, 36, 29}, {0, 90, 146}, {54, 108, 88}}

func newHubRegistry(t *testing.T, dir string) *DeviceRegistry {
	t.Helper()
	r := NewDeviceRegistry(dir)
	if err := r.OwnColorOverrides(); err != nil {
		t.Fatal(err)
	}
	if err := r.Load(); err != nil {
		t.Fatal(err)
	}
	return r
}

// The 27 November 2026 failure: the InkJoy bridge shared the hub's data dir,
// loaded devices.json at startup, and on shutdown wrote that stale copy back
// over it, erasing every override saved since. Overrides now live where no
// bridge writes, so they survive the bridge's save and the hub's restart.
func TestColorOverrideSurvivesBridgeOverwritingDevicesJSON(t *testing.T) {
	dir := t.TempDir()
	hub := newHubRegistry(t, dir)
	hub.MarkConnected("D0CF13EF4080")
	if err := hub.Save(); err != nil {
		t.Fatal(err)
	}

	bridge := NewDeviceRegistry(dir) // bridge starts: loads devices.json, no override yet
	if err := bridge.Load(); err != nil {
		t.Fatal(err)
	}

	if ok, err := hub.SetColorOverride("D0CF13EF4080", testOverride); !ok || err != nil {
		t.Fatalf("set: ok=%t err=%v", ok, err)
	}
	if err := hub.Save(); err != nil {
		t.Fatal(err)
	}

	if err := bridge.Save(); err != nil { // bridge shuts down over the hub's file
		t.Fatal(err)
	}

	restarted := newHubRegistry(t, dir)
	if got := restarted.ColorOverride("D0CF13EF4080"); len(got) != 6 || got[1] != testOverride[1] {
		t.Fatalf("override after bridge save + hub restart: %v", got)
	}
}

// Overrides saved by older builds inside devices.json move into
// color_overrides.json on the hub's first start, and devices.json stops
// carrying them.
func TestColorOverrideMigratesFromDevicesJSON(t *testing.T) {
	dir := t.TempDir()
	legacy := `[{"id":"D0CF13EF4080","type":"inkjoy","color_override":[[57,41,54],[154,163,160],[164,155,43],[118,36,29],[0,90,146],[54,108,88]]}]`
	if err := os.WriteFile(filepath.Join(dir, "devices.json"), []byte(legacy), 0644); err != nil {
		t.Fatal(err)
	}
	hub := newHubRegistry(t, dir)
	if got := hub.ColorOverride("D0CF13EF4080"); len(got) != 6 || got[4] != testOverride[4] {
		t.Fatalf("migrated override: %v", got)
	}
	if _, err := os.Stat(filepath.Join(dir, colorOverridesFile)); err != nil {
		t.Fatalf("%s not written: %v", colorOverridesFile, err)
	}
	if err := hub.Save(); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(filepath.Join(dir, "devices.json"))
	if strings.Contains(string(b), "color_override") {
		t.Fatalf("devices.json still carries overrides: %s", b)
	}

	// Once color_overrides.json exists it is the only source: a cleared
	// override stays cleared even if a stale devices.json still has one.
	if _, err := hub.SetColorOverride("D0CF13EF4080", nil); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "devices.json"), []byte(legacy), 0644); err != nil {
		t.Fatal(err)
	}
	if got := newHubRegistry(t, dir).ColorOverride("D0CF13EF4080"); got != nil {
		t.Fatalf("stale devices.json revived a cleared override: %v", got)
	}
}

// Only the hub's registry touches color_overrides.json; a bridge's registry
// loading from the same dir neither reads nor writes it.
func TestBridgeRegistryNeverWritesColorOverrides(t *testing.T) {
	dir := t.TempDir()
	legacy := `[{"id":"D0CF13EF4080","type":"inkjoy","color_override":[[1,2,3],[4,5,6],[7,8,9],[1,1,1],[2,2,2],[3,3,3]]}]`
	if err := os.WriteFile(filepath.Join(dir, "devices.json"), []byte(legacy), 0644); err != nil {
		t.Fatal(err)
	}
	bridge := NewDeviceRegistry(dir)
	if err := bridge.Load(); err != nil {
		t.Fatal(err)
	}
	if err := bridge.Save(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, colorOverridesFile)); !os.IsNotExist(err) {
		t.Fatalf("bridge registry created %s (err=%v)", colorOverridesFile, err)
	}
}

// An unreadable overrides file is an error, not an empty set the next save
// would overwrite.
func TestCorruptColorOverridesFileIsAnError(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, colorOverridesFile), []byte("{not json"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := NewDeviceRegistry(dir).OwnColorOverrides(); err == nil {
		t.Fatal("corrupt overrides file loaded without error")
	}
}

// A bridge whose data dir is the hub's keeps its device list in a subdirectory.
func TestBridgeRegistryDirAvoidsHubDir(t *testing.T) {
	hub, other := t.TempDir(), t.TempDir()
	if got := bridgeRegistryDir(hub, hub, "inkjoy"); got != filepath.Join(hub, "inkjoy-bridge") {
		t.Fatalf("shared dir: %s", got)
	}
	if got := bridgeRegistryDir(hub+"/.", hub, "inkjoy"); got == hub+"/." {
		t.Fatalf("differently spelled hub dir not caught: %s", got)
	}
	if got := bridgeRegistryDir(other, hub, "inkjoy"); got != other {
		t.Fatalf("separate dir changed: %s", got)
	}
}
