package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"net/http/httptest"
	"testing"

	"joyous-hub/bridgehub"
	"joyous-hub/protocol"
)

// onlineInkJoyBridge registers an online InkJoy bridge on h and returns the
// commands it is sent.
func onlineInkJoyBridge(t *testing.T, h *Hub) *[]protocol.CmdPayload {
	t.Helper()
	coord := bridgehub.NewCoordinator(nil, nil)
	var cmds []protocol.CmdPayload
	coord.SetCommandPublishObserver(func(_ string, cmd protocol.CmdPayload) {
		cmds = append(cmds, cmd)
	})
	hello, err := protocol.NewEnvelope(protocol.TypeHello, "inkjoy", protocol.HelloPayload{Kind: "inkjoy"})
	if err != nil {
		t.Fatal(err)
	}
	coord.HandleMessage(protocol.BridgeTopic("inkjoy", "presence"), hello)
	h.bridgeCoord = coord
	return &cmds
}

// Every calibration send (primaries, black prime, lo ladder) carries its chart
// in the command and leaves the library, and so every album, untouched.
func TestInkJoyCalibrationSendStoresNothing(t *testing.T) {
	h := buildTestHub(t)
	h.devices.OwnColorOverrides()
	cmds := onlineInkJoyBridge(t, h)
	const mac = "AABBCCDDEEFF"
	h.devices.MarkConnected(mac)
	dev, _ := h.devices.Get(inkjoyID(mac))
	if _, err := h.devices.SetColorOverride(dev.ID, testOverride); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		path, want string
	}{
		{"/api/calibration/inkjoy/send", "color-primaries-6ink-1600x1200.png"},
		{"/api/calibration/inkjoy-black-248/send", inkjoyBlackUniform248Name},
		{"/api/calibration/inkjoy-lo-ladder/send", inkjoyLoLadderName},
	} {
		*cmds = nil
		req := httptest.NewRequest("POST", tc.path, strings.NewReader(`{"device_id":"`+dev.ID+`"}`))
		rec := httptest.NewRecorder()
		switch {
		case strings.Contains(tc.path, "black"):
			h.handleInkJoyBlack248CalibrationSend(rec, req)
		case strings.Contains(tc.path, "ladder"):
			h.handleInkJoyLoLadderCalibrationSend(rec, req)
		default:
			h.handleInkJoyCalibrationSend(rec, req)
		}
		if rec.Code != 200 {
			t.Fatalf("%s: status %d: %s", tc.path, rec.Code, rec.Body)
		}
		if len(*cmds) != 1 || (*cmds)[0].Cmd != protocol.CmdSendImage {
			t.Fatalf("%s: bridge commands %+v", tc.path, *cmds)
		}
		var body protocol.SendImageBody
		if err := json.Unmarshal((*cmds)[0].Body, &body); err != nil {
			t.Fatal(err)
		}
		if body.ImageID != "" || body.Calibration == nil || body.Calibration.Name != tc.want || len(body.Calibration.PNG) == 0 {
			t.Fatalf("%s: body image_id=%q calibration=%+v", tc.path, body.ImageID, body.Calibration)
		}
		if len(body.ColorOverride) != 6 || body.ColorOverride[1] != (protocol.RGB{154, 163, 160}) {
			t.Fatalf("%s: colour override not sent: %v", tc.path, body.ColorOverride)
		}
	}
	imgs, err := h.images.ListImages()
	if err != nil {
		t.Fatal(err)
	}
	if len(imgs) != 0 {
		t.Fatalf("calibration sends stored %d library image(s): %+v", len(imgs), imgs)
	}
}

// A frame holds one calibration play file: the next calibration replaces it,
// and photo plays are left alone.
func TestSaveCalibrationKeepsOnePerFrame(t *testing.T) {
	c := NewInkJoyCache(t.TempDir())
	const mac = "AABBCCDDEEFF"
	if err := c.SaveExt(mac, "photo1", ".bin", []byte("photo")); err != nil {
		t.Fatal(err)
	}
	if err := c.SaveCalibration(mac, calibrationPlayPrefix+"aaaa1111", ".bin", []byte("one")); err != nil {
		t.Fatal(err)
	}
	if err := c.SaveCalibration(mac, calibrationPlayPrefix+"bbbb2222", ".png", []byte("two")); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(filepath.Join(c.dir, inkjoyMACDir(mac)))
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	if strings.Join(names, ",") != "calibration-bbbb2222.png,photo1.bin" {
		t.Fatalf("play cache: %v", names)
	}
}

// Calibration images stored by earlier builds are deleted at startup, with
// their renders and cached plays; photos are kept, even ones whose names
// mention a calibration chart.
func TestRemoveStoredCalibrationImages(t *testing.T) {
	dir := t.TempDir()
	store := NewImageStore(dir)
	png, err := inkjoyCalibrationPNG()
	if err != nil {
		t.Fatal(err)
	}
	var calIDs []string
	for _, name := range []string{"color-primaries-1600x1200.png", "color-primaries-8ink-2160x3060.png", inkjoyLoLadderName} {
		id, err := store.Store(bytes.NewReader(png), name)
		if err != nil {
			t.Fatal(err)
		}
		calIDs = append(calIDs, id)
	}
	keep := map[string]bool{}
	for _, name := range []string{"sunset.png", "color-primaries-photo-of-the-frame.png"} {
		id, err := store.Store(bytes.NewReader(png), name)
		if err != nil {
			t.Fatal(err)
		}
		keep[id] = true
	}
	play := NewInkJoyCache(dir)
	for _, id := range calIDs {
		if _, err := store.ServeBin(id); err != nil {
			t.Fatal(err)
		}
		if err := play.SaveExt("D0CF13EF4080", id, ".bin", []byte("x")); err != nil {
			t.Fatal(err)
		}
	}

	removed, err := store.RemoveStoredCalibrationImages(play.dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(removed) != len(calIDs) {
		t.Fatalf("removed %v", removed)
	}
	imgs, _ := store.ListImages()
	if len(imgs) != len(keep) {
		t.Fatalf("library after cleanup: %+v", imgs)
	}
	for _, m := range imgs {
		if !keep[m.ID] {
			t.Fatalf("kept %s", m.Name)
		}
	}
	for _, id := range calIDs {
		for _, pattern := range []string{filepath.Join(store.cacheDir(), id+"*"), filepath.Join(play.dir, "*", id+"*")} {
			if m, _ := filepath.Glob(pattern); len(m) != 0 {
				t.Fatalf("left behind %v", m)
			}
		}
	}
}

// A retry hands the bridge's resender the chart a calibration send carried
// and the colour override the hub sent (the bridge's own registry has none).
func TestInkJoyRetryKeepsCalibrationAndOverride(t *testing.T) {
	h := buildTestHub(t)
	retry := NewInkJoySendRetry(h)
	var got []*inkjoyRetryEntry
	retry.SetResender(func(e *inkjoyRetryEntry) error {
		got = append(got, e)
		return nil
	})
	cal := &protocol.CalibrationImage{Name: "color-primaries-6ink-1600x1200.png", PNG: []byte("png")}
	override := paletteToProtocolRGB(testOverride)
	retry.TrackCalibrationFromBridge("s1", "AABBCCDDEEFF", "http://hub", override, cal)
	retry.TrackFromBridge("s2", "AABBCCDDEE10", "img1", "", "http://hub", override)
	retry.doRetry(retry.pending["s1"])
	retry.doRetry(retry.pending["s2"])
	if len(got) != 2 || got[0].calibration != cal || got[1].calibration != nil {
		t.Fatalf("resent entries: %+v", got)
	}
	for _, e := range got {
		if len(e.colorOverride) != 6 {
			t.Fatalf("override lost on retry: %+v", e)
		}
	}
}
