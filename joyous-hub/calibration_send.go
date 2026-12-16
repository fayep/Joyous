package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"image/jpeg"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"joyous-hub/protocol"
)

// Calibration charts and test patterns are not library images. Each send
// draws the chart fresh and carries it in the bridge command
// (protocol.SendImageBody.Calibration); the bridge renders it and keeps one
// calibration play file per frame (InkJoyCache.SaveCalibration), replaced by
// the next calibration send. Nothing reaches the catalog, so a chart can't
// appear in an album or be picked for a scheduled send, and nothing builds up.

// calibrationPlayPrefix starts the name of a frame's calibration play file.
const calibrationPlayPrefix = "calibration-"

// sendInkJoyCalibration sends a calibration chart (name picks the encode, see
// protocol.CalibrationImage) to an InkJoy frame and returns the send ID.
func (h *Hub) sendInkJoyCalibration(dev *Device, name string, png []byte, sessionID string) (string, error) {
	if h.bridgeCoord == nil || !h.bridgeCoord.BridgeOnline(string(DeviceTypeInkJoy)) {
		return "", fmt.Errorf("inkjoy bridge offline")
	}
	if h.sendDelivery == nil {
		h.sendDelivery = NewSendDeliveryTracker()
	}
	send := h.sendDelivery.RegisterWithSession(dev.ID, "", sessionID)
	for _, id := range h.sendDelivery.FailOthersForDevice(dev.ID, send.ID, "superseded by a newer send") {
		h.publishSendEvent(id)
	}
	h.publishSendEvent(send.ID)
	payload, err := json.Marshal(calibrationSendBody(h, dev, name, png, send.ID))
	if err == nil {
		logOutbound("bridge cmd send.image device=%s calibration=%s (%dB)", dev.ID, name, len(png))
		err = h.bridgeCoord.PublishCommand(string(DeviceTypeInkJoy), protocol.CmdPayload{
			Cmd:      protocol.CmdSendImage,
			DeviceID: dev.ID,
			Body:     payload,
		})
	}
	logFrameSend(dev.ID, name, "inkjoy", err)
	if err != nil {
		h.sendDelivery.Fail(send.ID)
		h.publishSendEvent(send.ID)
		return "", err
	}
	h.saveCalibrationPreview(dev, png)
	return send.ID, nil
}

// calibrationSendBody is the bridge command body for a calibration send. The
// colour override still travels with it: the 10" and 28.5" snap flat charts
// to fixed inks, but the black-prime and lo-ladder patterns are dithered.
func calibrationSendBody(h *Hub, dev *Device, name string, png []byte, sendID string) protocol.SendImageBody {
	return protocol.SendImageBody{
		SendID:        sendID,
		HubBaseURL:    hubBaseURL(h.serverAddr),
		ColorOverride: paletteToProtocolRGB(h.devices.ColorOverride(dev.ID)),
		Transition:    dev.Transition,
		Calibration:   &protocol.CalibrationImage{Name: name, PNG: png},
	}
}

// saveCalibrationPreview shows the chart as the frame's current display. A
// calibration play isn't a library image, so there is no image preview to
// fall back on; the preview store holds one JPEG per frame.
func (h *Hub) saveCalibrationPreview(dev *Device, png []byte) {
	if h.displayPreview == nil {
		return
	}
	img, err := decodeAnyImage(png)
	if err != nil {
		return
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, scaleInkJoyDisplayPreview(img), &jpeg.Options{Quality: 85}); err != nil {
		return
	}
	if err := h.displayPreview.Save(dev.MAC, buf.Bytes()); err != nil {
		log.Printf("[%s] calibration preview save: %v", dev.MAC, err)
		return
	}
	h.devices.SetDisplayPreview(dev.MAC)
}

// encodeInkJoyCalibration renders a calibration chart carried in a send for
// an InkJoy panel: the 28.5"'s IJI3, or the 10"-format .bin.
func (s *ImageStore) encodeInkJoyCalibration(cal *protocol.CalibrationImage, portrait, nativeDims, inkjoy28 bool, colorOverride []PaletteRGB, transition string) ([]byte, error) {
	meta := ImageMeta{Name: cal.Name, FlatRGB: isFlatCalibrationName(cal.Name)}
	pipe := s.colorPipelineForMetaOverride(meta, colorOverride)
	if inkjoy28 {
		img, err := decodeAnyImage(cal.PNG)
		if err != nil {
			return nil, err
		}
		r, err := inkjoy28RenderImage(inkjoy28PanelImage(img, meta, portrait), meta.FlatRGB, pipe, colorOverride)
		if err != nil {
			return nil, err
		}
		return scanWrapInkJoy28(r.idx, s.inkjoy28Steps(r.lum, transition))
	}
	if bin, ok, err := programmaticInkJoyCalibrationBin(cal.Name, portrait); ok {
		return bin, err
	}
	// The whole chart as drawn (sized for the panel), never fitted with bars.
	img, _, err := prepareInkJoyFrameFromRaw(cal.PNG, CropRect{W: 1, H: 1}, portrait, 0, nativeDims)
	if err != nil {
		return nil, err
	}
	return encodeInkJoyBinFromRGBA(img, meta.FlatRGB, pipe, flatCalibrationWipeGrid(cal.Name), inkjoyTransition(transition))
}

// programmaticInkJoyCalibrationBin builds the 10" test patterns that are
// encoded straight to .bin rather than from their preview PNG.
func programmaticInkJoyCalibrationBin(name string, portrait bool) (bin []byte, ok bool, err error) {
	switch {
	case isBlackUniform248Calibration(name):
		if portrait {
			return nil, true, fmt.Errorf("black uniform calibration is landscape only")
		}
		return BuildBlackUniform248Bin(frameW, frameH), true, nil
	case isLoLadderPrimariesCalibration(name):
		if portrait {
			return nil, true, fmt.Errorf("lo-ladder calibration is landscape only")
		}
		return BuildLoLadderPrimariesBin(frameW, frameH), true, nil
	}
	return nil, false, nil
}

// SaveCalibration writes mac's calibration play file and deletes any earlier
// one, so each frame holds at most one. The name carries a content hash, so a
// changed chart gets a new URL and a frame can't skip it as already cached.
func (c *InkJoyCache) SaveCalibration(mac, name, ext string, data []byte) error {
	if err := c.SaveExt(mac, name, ext, data); err != nil {
		return err
	}
	keep := name + ext
	entries, err := os.ReadDir(filepath.Join(c.dir, inkjoyMACDir(mac)))
	if err != nil {
		return nil
	}
	for _, e := range entries {
		n := e.Name()
		if n != keep && strings.HasPrefix(n, calibrationPlayPrefix) && isPlayCacheFile(n) {
			os.Remove(filepath.Join(c.dir, inkjoyMACDir(mac), n))
		}
	}
	return nil
}

// storedCalibrationName matches the names under which earlier builds stored
// calibration charts and test patterns as library images.
var storedCalibrationName = regexp.MustCompile(`(?i)^color-primaries-(\d+ink-)?\d+x\d+\.png$`)

func isStoredCalibrationImage(name string) bool {
	if storedCalibrationName.MatchString(name) {
		return true
	}
	for _, n := range []string{
		inkjoyWhiteName, inkjoyGreenName, inkjoyGreenPetalsName, inkjoyGreenUniformName,
		inkjoyLoLadderName, inkjoyBlackUniform248Name,
	} {
		if strings.EqualFold(name, n) {
			return true
		}
	}
	return false
}

// RemoveStoredCalibrationImages deletes the calibration charts earlier builds
// stored in the library, with their renders and the frames' cached plays of
// them (playCacheDir is the InkJoy play cache, "" to skip). It returns the
// names it removed.
func (s *ImageStore) RemoveStoredCalibrationImages(playCacheDir string) ([]string, error) {
	imgs, err := s.ListImages()
	if err != nil {
		return nil, err
	}
	var removed []string
	for _, m := range imgs {
		if !isStoredCalibrationImage(m.Name) || !isPlainImageID(m.ID) {
			continue
		}
		if err := s.DeleteImage(m.ID); err != nil {
			return removed, err
		}
		removeGlob(filepath.Join(s.cacheDir(), m.ID+"*"))
		if playCacheDir != "" {
			removeGlob(filepath.Join(playCacheDir, "*", m.ID+".*"))
			removeGlob(filepath.Join(playCacheDir, "*", m.ID+"-p.*"))
			removeGlob(filepath.Join(playCacheDir, "*", m.ID+"~*"))
		}
		removed = append(removed, m.Name)
	}
	return removed, nil
}

// isPlainImageID guards the glob patterns built from an image ID.
func isPlainImageID(id string) bool {
	if id == "" {
		return false
	}
	for _, c := range id {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z') {
			return false
		}
	}
	return true
}

func removeGlob(pattern string) {
	matches, _ := filepath.Glob(pattern)
	for _, p := range matches {
		os.Remove(p)
	}
}
