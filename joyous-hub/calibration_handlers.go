package main

import (
	"encoding/json"
	"log"
	"net/http"
	"time"
)

const (
	// play_ack 113 can arrive before the panel finishes the wipe; hold before the next play.
	inkjoyPrePlayTimeout     = 5 * time.Minute
	inkjoyPrePlaySettleDelay = 90 * time.Second
)

// waitInkJoyPlayComplete waits for play_ack 113, then an extra settle period so the
// physical transition can finish before another play is queued.
func waitInkJoyPlayComplete(h *Hub, sendID string, playTimeout, settleDelay time.Duration) bool {
	if h.sendDelivery != nil {
		if h.sendDelivery.Wait(sendID, playTimeout) != sendStatusDelivered {
			return false
		}
	}
	if settleDelay <= 0 {
		return true
	}
	time.Sleep(settleDelay)
	return true
}

func (h *Hub) handleCalibrationPNG(w http.ResponseWriter, r *http.Request, kind string) {
	if !calibrationKindValid(kind) {
		http.Error(w, "unknown calibration kind", http.StatusNotFound)
		return
	}
	data, contentType, err := calibrationPNG(kind)
	// ?device=<id> previews the primaries chart that device would be sent.
	if id := r.URL.Query().Get("device"); kind == "inkjoy" && id != "" && h.devices != nil {
		if dev, ok := h.devices.Get(id); ok {
			_, data, err = inkjoyCalibrationChart(dev)
		}
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", contentType)
	if r.URL.Query().Has("device") {
		// Follows the device's ink count and orientation, which can change.
		w.Header().Set("Cache-Control", "no-cache")
	} else {
		w.Header().Set("Cache-Control", "public, max-age=86400")
	}
	w.Write(data)
}

func (h *Hub) handleInkJoyCalibrationSend(w http.ResponseWriter, r *http.Request) {
	dev, ok := h.inkjoyCalibrationDevice(w, r)
	if !ok {
		return
	}
	name, png, err := inkjoyCalibrationChart(dev)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	log.Printf("inkjoy calibration: sending %d-ink primaries chart to %s", len(dev.InkNames()), dev.ID)
	h.writeCalibrationSend(w, r, dev, name, png)
}

// inkjoyCalibrationDevice decodes {"device_id": …} and looks the frame up,
// writing the error response itself when it fails.
func (h *Hub) inkjoyCalibrationDevice(w http.ResponseWriter, r *http.Request) (*Device, bool) {
	var body struct {
		DeviceID string `json:"device_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.DeviceID == "" {
		http.Error(w, "device_id required", http.StatusBadRequest)
		return nil, false
	}
	dev, ok := h.devices.Get(body.DeviceID)
	if !ok {
		http.Error(w, "device not found", http.StatusNotFound)
		return nil, false
	}
	return dev, true
}

// writeCalibrationSend sends a calibration chart to dev and writes the
// {ok, send_id} response.
func (h *Hub) writeCalibrationSend(w http.ResponseWriter, r *http.Request, dev *Device, name string, png []byte) {
	sendID, err := h.sendInkJoyCalibration(dev, name, png, requestSessionID(r))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{
		"ok":      true,
		"send_id": sendID,
	})
}

func (h *Hub) handleInkJoyBlack248CalibrationSend(w http.ResponseWriter, r *http.Request) {
	dev, ok := h.inkjoyCalibrationDevice(w, r)
	if !ok {
		return
	}
	png, err := inkjoyBlackUniform248PNG()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	log.Printf("inkjoy calibration: black uniform lo=248 prime")
	h.writeCalibrationSend(w, r, dev, inkjoyBlackUniform248Name, png)
}

func (h *Hub) handleInkJoyLoLadderCalibrationSend(w http.ResponseWriter, r *http.Request) {
	dev, ok := h.inkjoyCalibrationDevice(w, r)
	if !ok {
		return
	}
	png, err := loLadderPrimariesPNG()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	log.Printf("inkjoy calibration: lo-ladder primaries × lo grid (play 2/2)")
	h.writeCalibrationSend(w, r, dev, inkjoyLoLadderName, png)
}

func (h *Hub) handleSamsungCalibration(w http.ResponseWriter, r *http.Request, frameID string) {
	if !validFrameID(frameID) {
		http.Error(w, "invalid frame id", http.StatusBadRequest)
		return
	}
	if h.samsung == nil {
		http.Error(w, "samsung not configured", http.StatusInternalServerError)
		return
	}
	frameID = h.resolveSamsungFrameID(frameID)
	dev := h.samsungDeviceByFrameID(frameID)
	if dev == nil {
		http.Error(w, "frame not registered on hub", http.StatusNotFound)
		return
	}
	profile := h.samsungDisplayProfile(dev, frameID)
	pngData, err := samsungCalibrationPNG(profile.Width, profile.Height)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if err := h.samsung.StorePNG(frameID, pngData); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if err := h.requireSamsungBridge(); err != nil {
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
		return
	}
	var sendID string
	if h.sendDelivery != nil {
		if etag, _, ok := h.samsung.PNGInfo(frameID); ok {
			send := h.sendDelivery.RegisterWithSession(dev.ID, "", requestSessionID(r))
			h.sendDelivery.BindSamsung(send.ID, frameID, etag)
			sendID = send.ID
			h.publishSendEvent(sendID)
		}
	}
	if err := h.publishSamsungPushCmd(dev.ID, sendID); err != nil {
		if sendID != "" {
			h.sendDelivery.Fail(sendID)
			h.publishSendEvent(sendID)
		}
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	out := map[string]any{"ok": true, "delegated": "samsung-bridge"}
	if sendID != "" {
		out["send_id"] = sendID
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(out)
}
