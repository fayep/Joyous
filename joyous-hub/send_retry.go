package main

import (
	"log"
	"sync"
	"time"

	"joyous-hub/protocol"
)

const (
	inkjoySendAckTimeout  = 90 * time.Second
	inkjoySendRetryDelay  = 45 * time.Second
	inkjoySendMaxAttempts = 12
	inkjoySendMaxAge      = 30 * time.Minute
)

// InkJoySendRetry re-publishes play commands when a frame is offline or never acks.
type InkJoySendRetry struct {
	hub *Hub
	mu  sync.Mutex
	// sendID → entry
	pending map[string]*inkjoyRetryEntry
	// deviceID → sendID (latest pending send per frame)
	byDevice map[string]string
	// optional: bridge→hub send delivery reports
	onSendComplete func(body protocol.SendCompletePayload)
	// optional: bridge-local resend
	resend InkJoyRetryResender
}

type inkjoyRetryEntry struct {
	sendID        string
	deviceID      string
	imageID       string
	overlayToken  string
	hubBaseURL    string
	colorOverride []protocol.RGB
	// calibration is set for a calibration send: retries re-render it,
	// since there is no library image to rebuild the send from.
	calibration *protocol.CalibrationImage
	attempts    int
	created     time.Time
	lastAttempt time.Time
	ackTimer    *time.Timer
}

// InkJoyRetryResender re-publishes a pending InkJoy send (bridge mode).
type InkJoyRetryResender func(entry *inkjoyRetryEntry) error

func NewInkJoySendRetry(hub *Hub) *InkJoySendRetry {
	return &InkJoySendRetry{
		hub:      hub,
		pending:  make(map[string]*inkjoyRetryEntry),
		byDevice: make(map[string]string),
	}
}

func (r *InkJoySendRetry) SetSendCompleteNotifier(fn func(body protocol.SendCompletePayload)) {
	r.onSendComplete = fn
}

func (r *InkJoySendRetry) SetResender(fn InkJoyRetryResender) {
	r.resend = fn
}

func (r *InkJoySendRetry) notifySendComplete(body protocol.SendCompletePayload) {
	if r.onSendComplete != nil && body.SendID != "" && body.DeviceID != "" {
		r.onSendComplete(body)
	}
}

func (r *InkJoySendRetry) deviceIDForSend(sendID string) string {
	r.mu.Lock()
	entry := r.pending[sendID]
	r.mu.Unlock()
	if entry != nil {
		return entry.deviceID
	}
	if r.hub != nil && r.hub.sendDelivery != nil {
		if d := r.hub.sendDelivery.Get(sendID); d != nil {
			return d.DeviceID
		}
	}
	return ""
}

// sendFinished reports whether a tracked send no longer needs retrying: its
// delivery is known and no longer pending or downloading. A send the tracker
// doesn't know is finished on the hub (Register always precedes Track there),
// but not in the bridge (it has a resender): the hub registers sends in its
// own tracker, so the bridge's never has them, and treating them as finished
// dropped every bridge retry silently (a 28.5" play lost while its battery
// was low on 14 Dec 2026 was never re-sent). The bridge stops on play_ack
// complete, a newer send to the frame, or the attempt and age limits.
func (r *InkJoySendRetry) sendFinished(sendID string) bool {
	d := r.hub.sendDelivery.Get(sendID)
	if d == nil {
		return r.resend == nil
	}
	return d.Status != sendStatusPending && d.Status != sendStatusDownloading
}

// Track watches an InkJoy send until play_ack completes or retries are exhausted.
func (r *InkJoySendRetry) Track(sendID, deviceID, imageID, overlayToken string) {
	r.track(sendID, deviceID, imageID, overlayToken, "", nil, nil)
}

// TrackFromBridge is Track with hub_base_url and the hub-resolved color
// override for bridge-side encode retries — see protocol.SendImageBody.ColorOverride.
func (r *InkJoySendRetry) TrackFromBridge(sendID, deviceID, imageID, overlayToken, hubBaseURL string, colorOverride []protocol.RGB) {
	r.track(sendID, deviceID, imageID, overlayToken, hubBaseURL, colorOverride, nil)
}

// TrackCalibrationFromBridge is TrackFromBridge for a calibration send.
func (r *InkJoySendRetry) TrackCalibrationFromBridge(sendID, deviceID, hubBaseURL string, colorOverride []protocol.RGB, cal *protocol.CalibrationImage) {
	r.track(sendID, deviceID, "", "", hubBaseURL, colorOverride, cal)
}

func (r *InkJoySendRetry) track(sendID, deviceID, imageID, overlayToken, hubBaseURL string, colorOverride []protocol.RGB, cal *protocol.CalibrationImage) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if oldSendID, ok := r.byDevice[deviceID]; ok && oldSendID != sendID {
		r.removeLocked(oldSendID)
	}
	// bridgeDeliverInkJoyImage calls TrackFromBridge on every successful
	// publish, including bridge-mode resends (doRetry's r.resend callback) —
	// not just the first send for this sendID. Preserve attempts/created
	// across those re-tracks, or the give-up limits (inkjoySendMaxAttempts/
	// inkjoySendMaxAge) never trip: doRetry can't increment the old *entry
	// itself since this replaces it in r.pending before doRetry's post-resend
	// code runs.
	attempts := 1
	created := time.Now()
	if existing, ok := r.pending[sendID]; ok {
		attempts = existing.attempts + 1
		created = existing.created
		if existing.ackTimer != nil {
			existing.ackTimer.Stop()
		}
	}
	entry := &inkjoyRetryEntry{
		sendID:        sendID,
		deviceID:      deviceID,
		imageID:       imageID,
		overlayToken:  overlayToken,
		hubBaseURL:    hubBaseURL,
		colorOverride: colorOverride,
		calibration:   cal,
		attempts:      attempts,
		created:       created,
		lastAttempt:   time.Now(),
	}
	r.pending[sendID] = entry
	r.byDevice[deviceID] = sendID
	r.scheduleAckTimeoutLocked(entry)
}

func (r *InkJoySendRetry) Clear(sendID string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.removeLocked(sendID)
}

func (r *InkJoySendRetry) Attempts(sendID string) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	if e, ok := r.pending[sendID]; ok {
		return e.attempts
	}
	return 0
}

func (r *InkJoySendRetry) OnDeviceLogin(deviceID string) {
	r.triggerRetry(deviceID, true)
}

func (r *InkJoySendRetry) OnDeviceHeart(deviceID string) {
	r.triggerRetry(deviceID, false)
}

func (r *InkJoySendRetry) OnPlayAck(msgid string, result int) {
	if r.hub == nil || r.hub.sendDelivery == nil {
		return
	}
	sendID := r.hub.sendDelivery.SendIDForInkJoyMsgid(msgid)
	if sendID == "" {
		return
	}
	deviceID := r.deviceIDForSend(sendID)
	if deviceID == "" {
		return
	}
	switch result {
	case inkjoyAckComplete:
		r.Clear(sendID)
		r.hub.sendDelivery.CompleteInkJoy(msgid, true)
		r.notifySendComplete(protocol.SendCompletePayload{
			SendID: sendID, DeviceID: deviceID, Success: true, Phase: "delivered",
		})
	case inkjoyAckInterrupted:
		r.onFailure(sendID, msgid, deviceID)
	default:
		if inkjoyIsProgressResult(result) {
			r.resetAckTimeout(sendID)
			r.notifySendComplete(protocol.SendCompletePayload{
				SendID: sendID, DeviceID: deviceID, Success: true, Phase: "downloading",
			})
		}
	}
}

func (r *InkJoySendRetry) triggerRetry(deviceID string, immediate bool) {
	r.mu.Lock()
	sendID, ok := r.byDevice[deviceID]
	if !ok {
		r.mu.Unlock()
		return
	}
	entry, ok := r.pending[sendID]
	if !ok {
		r.mu.Unlock()
		return
	}
	if !immediate && time.Since(entry.lastAttempt) < inkjoySendRetryDelay {
		r.mu.Unlock()
		return
	}
	if r.sendFinished(sendID) {
		r.removeLocked(sendID)
		r.mu.Unlock()
		return
	}
	r.mu.Unlock()
	r.doRetry(entry)
}

func (r *InkJoySendRetry) onFailure(sendID, msgid, deviceID string) {
	r.mu.Lock()
	entry, ok := r.pending[sendID]
	if !ok {
		r.mu.Unlock()
		if r.hub.sendDelivery != nil {
			r.hub.sendDelivery.CompleteInkJoy(msgid, false)
		}
		r.notifySendComplete(protocol.SendCompletePayload{
			SendID: sendID, DeviceID: deviceID, Success: false, Detail: "interrupted", Phase: "failed",
		})
		return
	}
	if entry.ackTimer != nil {
		entry.ackTimer.Stop()
		entry.ackTimer = nil
	}
	exhausted := entry.attempts >= inkjoySendMaxAttempts || time.Since(entry.created) > inkjoySendMaxAge
	if exhausted {
		delete(r.pending, sendID)
		delete(r.byDevice, entry.deviceID)
		r.mu.Unlock()
		if r.hub.sendDelivery != nil {
			r.hub.sendDelivery.CompleteInkJoy(msgid, false)
		}
		r.notifySendComplete(protocol.SendCompletePayload{
			SendID: sendID, DeviceID: deviceID, Success: false, Detail: "interrupted", Phase: "failed",
		})
		return
	}
	devID := entry.deviceID
	imageID := entry.imageID
	attempts := entry.attempts
	r.mu.Unlock()
	// Frame aborted this msgid; a same-id replay would be skipped. Mint a new one next publish.
	if r.hub.sendDelivery != nil {
		r.hub.sendDelivery.UnbindInkJoy(sendID)
	}
	log.Printf("inkjoy send interrupted device=%s image=%s attempt=%d — will retry", devID, imageID, attempts)
	r.notifySendComplete(protocol.SendCompletePayload{
		SendID: sendID, DeviceID: devID, Success: true, Detail: "interrupted", Phase: "retrying",
	})
	time.AfterFunc(inkjoySendRetryDelay, func() { r.retryBySendID(sendID) })
}

func (r *InkJoySendRetry) retryBySendID(sendID string) {
	r.mu.Lock()
	entry, ok := r.pending[sendID]
	if !ok {
		r.mu.Unlock()
		return
	}
	r.mu.Unlock()
	r.doRetry(entry)
}

func (r *InkJoySendRetry) onAckTimeout(sendID string) {
	r.mu.Lock()
	entry, ok := r.pending[sendID]
	if !ok {
		r.mu.Unlock()
		return
	}
	if r.hub.sendDelivery == nil {
		r.mu.Unlock()
		return
	}
	if r.sendFinished(sendID) {
		r.removeLocked(sendID)
		r.mu.Unlock()
		return
	}
	if entry.attempts >= inkjoySendMaxAttempts || time.Since(entry.created) > inkjoySendMaxAge {
		r.removeLocked(sendID)
		r.mu.Unlock()
		r.hub.sendDelivery.Fail(sendID)
		r.notifySendComplete(protocol.SendCompletePayload{
			SendID: sendID, DeviceID: entry.deviceID, Success: false, Detail: "timeout", Phase: "failed",
		})
		log.Printf("inkjoy send gave up device=%s image=%s after %d attempts", entry.deviceID, entry.imageID, entry.attempts)
		return
	}
	devID := entry.deviceID
	imageID := entry.imageID
	attempts := entry.attempts
	r.mu.Unlock()
	// Mint a fresh play msgid — reusing the unacked id can be ignored by the
	// frame if it saw the first publish but never got far enough to ack.
	if r.hub.sendDelivery != nil {
		r.hub.sendDelivery.UnbindInkJoy(sendID)
	}
	log.Printf("inkjoy send no play_ack device=%s image=%s attempt=%d — retrying", devID, imageID, attempts)
	r.notifySendComplete(protocol.SendCompletePayload{
		SendID: sendID, DeviceID: devID, Success: true, Detail: "timeout", Phase: "retrying",
	})
	r.doRetry(entry)
}

func (r *InkJoySendRetry) doRetry(entry *inkjoyRetryEntry) {
	if r.resend != nil {
		// bridgeDeliverInkJoyImage calls TrackFromBridge (see track(), which
		// carries attempts/created forward and reschedules the ack timer)
		// before it even attempts the MQTT publish below — on both success
		// and publish failure. So there's nothing left to update on `entry`
		// here; it's already stale by the time resend() returns. Only log.
		if err := r.resend(entry); err != nil {
			log.Printf("inkjoy send retry publish failed device=%s: %v", entry.deviceID, err)
		}
		return
	}
	if r.hub == nil {
		return
	}
	if entry.calibration != nil {
		// Only the bridge (which has a resender) tracks calibration sends.
		r.Clear(entry.sendID)
		return
	}
	dev, ok := r.hub.devices.Get(entry.deviceID)
	if !ok {
		r.Clear(entry.sendID)
		return
	}
	if r.hub.sendDelivery != nil && r.sendFinished(entry.sendID) {
		r.Clear(entry.sendID)
		return
	}
	err := r.hub.sendInkJoyImage(dev, entry.imageID, entry.overlayToken, entry.sendID, nil, nil)
	r.mu.Lock()
	defer r.mu.Unlock()
	cur, ok := r.pending[entry.sendID]
	if !ok || cur != entry {
		return
	}
	entry.attempts++
	entry.lastAttempt = time.Now()
	if err != nil {
		log.Printf("inkjoy send retry publish failed device=%s: %v", entry.deviceID, err)
	}
	r.scheduleAckTimeoutLocked(entry)
}

func (r *InkJoySendRetry) resetAckTimeout(sendID string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if entry, ok := r.pending[sendID]; ok {
		r.scheduleAckTimeoutLocked(entry)
	}
}

func (r *InkJoySendRetry) scheduleAckTimeoutLocked(entry *inkjoyRetryEntry) {
	if entry.ackTimer != nil {
		entry.ackTimer.Stop()
	}
	sendID := entry.sendID
	entry.ackTimer = time.AfterFunc(inkjoySendAckTimeout, func() {
		r.onAckTimeout(sendID)
	})
}

func (r *InkJoySendRetry) removeLocked(sendID string) {
	entry, ok := r.pending[sendID]
	if !ok {
		return
	}
	if entry.ackTimer != nil {
		entry.ackTimer.Stop()
	}
	delete(r.pending, sendID)
	if r.byDevice[entry.deviceID] == sendID {
		delete(r.byDevice, entry.deviceID)
	}
}
