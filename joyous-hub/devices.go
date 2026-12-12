package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"joyous-hub/inkjoybridge"
)

// DeviceType identifies how to reach a photo frame.
type DeviceType string

const (
	DeviceTypeInkJoy  DeviceType = "inkjoy"
	DeviceTypeSamsung DeviceType = "samsung"
	DeviceTypeNixplay DeviceType = "nixplay"
	// DeviceTypeRemarkable is a reMarkable Paper Pro tablet: its power-off
	// screen, replaced over SSH (see remarkable.go, main_remarkable_bridge.go).
	DeviceTypeRemarkable DeviceType = "remarkable"
)

// SamsungRecentWindow is retained for diagnostics / future "last contact age" UI.
// Active/asleep for Samsung is not based on this window — see ApplySamsungConnected.
const SamsungRecentWindow = 5 * time.Minute

// Device holds runtime state for a connected or discovered frame.
type Device struct {
	ID   string     `json:"id"`
	Type DeviceType `json:"type"`
	Name string     `json:"name,omitempty"`
	MAC  string     `json:"mac,omitempty"`
	IP   string     `json:"ip,omitempty"`
	// LastIP is the most recent Samsung LAN address used for WoL/magic wake.
	// Kept across network sleep, deep-sleep IP clear, and process Load — clearing
	// live IP must not erase the only address wake can target.
	LastIP      string `json:"last_ip,omitempty"`
	USN         string `json:"usn,omitempty"`
	Location    string `json:"location,omitempty"`
	Firmware    string `json:"firmware,omitempty"`
	Battery     int    `json:"battery"`
	PowerSource string `json:"power_source,omitempty"` // samsung: ac, usb, wireless
	// Samsung battery history (API-only; not persisted on Device in devices.json).
	BatterySamples    int                    `json:"battery_samples,omitempty"`
	BatteryDelta      *int                   `json:"battery_delta,omitempty"`
	BatteryPushDelta  *int                   `json:"battery_push_delta,omitempty"`
	BatteryAt         time.Time              `json:"battery_at,omitempty"`
	BatteryHistory    []SamsungBatterySample `json:"battery_history,omitempty"`
	RSSI              int                    `json:"rssi"`
	Connected         bool                   `json:"connected"`
	LastSeen          time.Time              `json:"last_seen"`
	LastAction        string                 `json:"last_action,omitempty"`
	MDCPin            string                 `json:"mdc_pin,omitempty"`
	MDCMAC            string                 `json:"mdc_mac,omitempty"`             // optional WoL target
	DisplayCropFormat string                 `json:"display_crop_format,omitempty"` // e.g. "16:9"
	DisplayWidth      int                    `json:"display_width,omitempty"`
	DisplayHeight     int                    `json:"display_height,omitempty"`
	// InkJoy-specific
	SleepBeginTime   string    `json:"sleep_begin_time,omitempty"`
	SleepEndTime     string    `json:"sleep_end_time,omitempty"`
	LastImageID      string    `json:"last_image_id,omitempty"`
	LastOverlayHash  string    `json:"last_overlay_hash,omitempty"`
	DisplayPreviewAt time.Time `json:"display_preview_at,omitempty"`
	HubIP            string    `json:"hub_ip,omitempty"`            // hub's LAN IP as seen via this frame's MQTT socket
	Portrait         bool      `json:"portrait,omitempty"`          // frame orientation preference (UI and/or Seeed KEY1)
	Orientation      int       `json:"orientation"`                 // heart orientation (0/90/180/270); accel unreliable on real frames
	HardwareModel    int       `json:"hardware_model,omitempty"`    // H from login ver; see inkjoybridge.HardwareModelSeeed
	Panel            string    `json:"panel,omitempty"`             // panel SKU from login (e.g. "10", "28.5"); see inkjoybridge.PanelGeometries
	ProtocolT        int       `json:"protocol_t,omitempty"`        // T from login ver; see inkjoybridge.InkJoyPNGProtocolT
	DeepSleepActive  bool      `json:"deep_sleep_active,omitempty"` // samsung: overnight deep sleep (button wake)
	// The per-device ink palette override isn't a Device field: the hub owns it
	// and keeps it in color_overrides.json (DeviceRegistry.ColorOverride), out
	// of reach of the bridges' copies of the device list.
	// DeviceReportedP2 is the device's own factory/NVS P2 calibration, reported
	// at login (see inkjoybridge.LoginInfo.P2). Distinct from the hub's colour override
	// (a human-saved override via the calibration UI) — this is what the UI
	// pre-fills with before any human override exists, so a Seeed clone (or
	// other non-real-InkJoy panel) starts from a value tuned for its own panel
	// instead of the real-InkJoy-panel bridge default.
	DeviceReportedP2 *[6]PaletteRGB `json:"device_reported_p2,omitempty"`
	// Transition is the panel's refresh transition: a 10" wipe (see
	// inkJoyWipeChoices) or a 28.5" transition (inkJoy28WipeChoices), by
	// TransitionKind. "" means the standard luminance transition.
	Transition string `json:"transition,omitempty"`
	// SessionDeviceID / SessionUID are the login session IDs this frame holds
	// (from the cloud's login_ack, or its own pubkey_report). When the bridge
	// has to answer a login itself it reuses them, so it never changes the
	// frame's identity (see inkjoybridge.SessionIDStore).
	SessionDeviceID string `json:"session_device_id,omitempty"`
	SessionUID      string `json:"session_uid,omitempty"`
	bridgeID        string `json:"-"` // owning bridge when synced via joyous protocol
}

// DeviceRegistry tracks known frames in memory and persists them to disk.
type DeviceRegistry struct {
	mu  sync.RWMutex
	m   map[string]*Device
	dir string

	// colorOverrides is each device's ink palette override: one RGB per ink,
	// in palette-index order (6, or 8 for the 28.5"; see InkNames), captured
	// at save time. A device with no entry uses its panel's standard palette;
	// an override doesn't follow later changes to that standard. Persisted to
	// color_overrides.json only when ownsColorOverrides (the hub).
	colorOverrides       map[string][]PaletteRGB
	ownsColorOverrides   bool
	colorOverridesLoaded bool
}

// NewDeviceRegistry creates a DeviceRegistry. Call Load() to restore from disk.
func NewDeviceRegistry(dir string) *DeviceRegistry {
	return &DeviceRegistry{m: make(map[string]*Device), dir: dir}
}

func inkjoyID(mac string) string { return mac }

func samsungID(ip string) string { return samsungProvisionalRegistryID(ip) }

func (r *DeviceRegistry) findSamsungByIPLocked(ip string) *Device {
	if ip == "" {
		return nil
	}
	if d, ok := r.m[samsungProvisionalRegistryID(ip)]; ok {
		return d
	}
	for _, d := range r.m {
		if d.Type == DeviceTypeSamsung && d.IP == ip {
			return d
		}
	}
	return nil
}

// FindSamsungByIP returns a Samsung device currently at the given IP.
func (r *DeviceRegistry) FindSamsungByIP(ip string) *Device {
	r.mu.RLock()
	defer r.mu.RUnlock()
	d := r.findSamsungByIPLocked(ip)
	if d == nil {
		return nil
	}
	cp := *d
	return &cp
}

// FindSamsungByMAC returns a Samsung device with the given WiFi MAC.
func (r *DeviceRegistry) FindSamsungByMAC(mac string) *Device {
	norm, ok := normalizeSamsungMAC(mac)
	if !ok {
		return nil
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	if d, ok := r.m[samsungRegistryID(norm)]; ok {
		cp := *d
		return &cp
	}
	for _, d := range r.m {
		if d.Type != DeviceTypeSamsung {
			continue
		}
		if m, ok := samsungDeviceMAC(d); ok && m == norm {
			cp := *d
			return &cp
		}
	}
	return nil
}

// SamsungRecentlySeen reports whether the frame contacted the hub within SamsungRecentWindow.
func SamsungRecentlySeen(lastSeen time.Time) bool {
	return !lastSeen.IsZero() && time.Since(lastSeen) < SamsungRecentWindow
}

// samsungActionProvesAwake reports whether LastAction indicates the frame was reachable while awake.
func samsungActionProvesAwake(action string) bool {
	switch action {
	case "mdc_session", "mdc_push", "mdc_wake", "mdc_battery", "content.json", "png":
		return true
	default:
		return false
	}
}

// ApplySamsungConnected sets Connected for Samsung devices from awake/sleep proof
// (InkJoy unchanged). Rule of thumb: a successful push means the frame was on; if
// the hub did not sleep it, treat it as on until NoteSamsungSlept (including the
// idle-sleep mark scheduled from the frame's MDC sleep-time setting).
// No live IP means not online — DHCP can move the frame after deep sleep / restart.
func ApplySamsungConnected(d *Device) {
	if d == nil || d.Type != DeviceTypeSamsung {
		return
	}
	if d.IP == "" {
		d.Connected = false
		return
	}
	if d.LastAction == "mdc_sleep" || d.LastAction == "mdc_deep_sleep" {
		d.Connected = false
		return
	}
	d.Connected = samsungActionProvesAwake(d.LastAction)
}

// Get returns a device by ID, or nil.
func (r *DeviceRegistry) Get(id string) (*Device, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	d, ok := r.m[id]
	if !ok {
		return nil, false
	}
	cp := *d
	return &cp, true
}

// MarkConnected records that an InkJoy frame with the given MAC has connected.
func (r *DeviceRegistry) MarkConnected(mac string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	d := r.getOrCreateInkJoy(mac)
	d.Connected = true
	d.LastSeen = time.Now()
}

// SetHubIP records the hub's LAN IP as observed from this frame's MQTT socket.
func (r *DeviceRegistry) SetHubIP(mac, ip string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	d := r.getOrCreateInkJoy(mac)
	d.HubIP = ip
}

// MarkDisconnected marks the device as offline.
func (r *DeviceRegistry) MarkDisconnected(id string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if d, ok := r.m[id]; ok {
		d.Connected = false
	}
}

// MarkShutdown records that an InkJoy frame explicitly reported going to
// sleep (nightly wifi_sleep window, low battery, power key, etc.) before
// going dark — distinct from just timing out, so status views can show
// "asleep" rather than "unreachable". LastAction is normalized to
// "shutdown" internally regardless of which wire action name (real frames
// send "sleep"; see broker.go SleepInfo) triggered it, so hub-internal
// state and UI checks don't have to track the wire vocabulary.
func (r *DeviceRegistry) MarkShutdown(mac string, info inkjoybridge.SleepInfo) {
	r.mu.Lock()
	defer r.mu.Unlock()
	d := r.getOrCreateInkJoy(mac)
	d.Connected = false
	d.LastSeen = time.Now()
	d.LastAction = "shutdown"
	if info.Battery > 0 {
		d.Battery = info.Battery
	}
}

// UpdateHeart applies telemetry from a heart message.
func (r *DeviceRegistry) UpdateHeart(mac string, info inkjoybridge.HeartInfo) {
	r.mu.Lock()
	d := r.getOrCreateInkJoy(mac)
	d.Battery = info.Battery
	d.RSSI = info.RSSI
	d.Orientation = info.Orientation
	if info.Firmware != "" {
		d.Firmware = info.Firmware
	}
	// Seeed EE02 and GooDisplay both report a deliberate preference via
	// KEY1 → heart.orientation (0=portrait, 90=landscape). Real InkJoy
	// accel values are unreliable, so we only mirror orientation into
	// Portrait for our own clone hardware (LocalOnlyHardware).
	portraitChanged := false
	if inkjoybridge.LocalOnlyHardware(d.HardwareModel) {
		switch info.Orientation {
		case 0, 180:
			if !d.Portrait {
				d.Portrait = true
				portraitChanged = true
			}
		case 90, 270:
			if d.Portrait {
				d.Portrait = false
				portraitChanged = true
			}
		}
	}
	d.LastSeen = time.Now()
	d.LastAction = "heart"
	r.mu.Unlock()
	if portraitChanged {
		_ = r.Save()
	}
}

// LoginSleepMismatch is returned by UpdateLogin when a frame's self-reported
// sleep window doesn't match what the hub already has configured for it —
// a sign the frame's RTC-held schedule was reset (reflash, brownout, full
// power loss) and needs a corrective wifi_sleep republish. BeginTime/EndTime
// are the hub's own (authoritative) values to republish.
type LoginSleepMismatch struct {
	BeginTime string
	EndTime   string
}

// UpdateLogin applies telemetry from a login message. The hub's already-
// configured sleep window is authoritative and is never overwritten by what
// the frame echoes back — except on a device's very first-ever login, where
// there's nothing configured yet to defend, so the frame's report (e.g. its
// NVS/RTC default) is adopted as a starting point. Any other mismatch is
// reported back via the return value so the caller can republish wifi_sleep
// to correct the frame (see inkjoyDeviceAdapter.UpdateLogin).
func (r *DeviceRegistry) UpdateLogin(mac string, info inkjoybridge.LoginInfo) *LoginSleepMismatch {
	r.mu.Lock()
	defer r.mu.Unlock()
	d := r.getOrCreateInkJoy(mac)
	if info.Firmware != "" {
		d.Firmware = info.Firmware
	}
	if info.HardwareModel > 0 {
		d.HardwareModel = info.HardwareModel
	}
	if info.Panel != "" {
		d.Panel = info.Panel
	}
	if info.ProtocolT > 0 {
		d.ProtocolT = info.ProtocolT
	}
	if info.P2 != nil {
		p := [6]PaletteRGB{}
		for i, rgb := range info.P2 {
			p[i] = PaletteRGB{rgb[0], rgb[1], rgb[2]}
		}
		d.DeviceReportedP2 = &p
	}
	var mismatch *LoginSleepMismatch
	if d.SleepBeginTime == "" && d.SleepEndTime == "" {
		d.SleepBeginTime = info.SleepBeginTime
		d.SleepEndTime = info.SleepEndTime
	} else if !sameHHMM(d.SleepBeginTime, info.SleepBeginTime) || !sameHHMM(d.SleepEndTime, info.SleepEndTime) {
		mismatch = &LoginSleepMismatch{BeginTime: d.SleepBeginTime, EndTime: d.SleepEndTime}
	}
	d.LastSeen = time.Now()
	d.LastAction = "login"
	return mismatch
}

// sameHHMM compares two HH:MM strings by value in minutes-since-midnight, so
// the frame's unpadded "H:MM" (see the firmware's minToHHMM) and the hub's
// zero-padded "HH:MM" compare equal when they mean the same time.
func sameHHMM(a, b string) bool {
	am, aok := parseHHMMMinutes(a)
	bm, bok := parseHHMMMinutes(b)
	return aok && bok && am == bm
}

func parseHHMMMinutes(s string) (int, bool) {
	h, m, ok := strings.Cut(s, ":")
	if !ok {
		return 0, false
	}
	hh, err1 := strconv.Atoi(h)
	mm, err2 := strconv.Atoi(m)
	if err1 != nil || err2 != nil || hh < 0 || hh > 23 || mm < 0 || mm > 59 {
		return 0, false
	}
	return hh*60 + mm, true
}

// SetLastImage records the most recently sent image for a device.
func (r *DeviceRegistry) SetLastImage(deviceID, imageID, overlayHash string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	d, ok := r.m[deviceID]
	if !ok {
		return
	}
	d.LastImageID = imageID
	d.LastOverlayHash = overlayHash
	d.DisplayPreviewAt = time.Time{}
}

// SetDisplayPreview marks an externally fetched preview as current (clears hub album thumb).
func (r *DeviceRegistry) SetDisplayPreview(mac string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	d := r.getOrCreateInkJoy(mac)
	d.DisplayPreviewAt = time.Now()
	d.LastImageID = ""
	d.LastOverlayHash = ""
}

// SetDisplayPreviewAt restores display preview timestamp from disk cache (startup).
func (r *DeviceRegistry) SetDisplayPreviewAt(mac string, at time.Time) {
	r.mu.Lock()
	defer r.mu.Unlock()
	d := r.getOrCreateInkJoy(mac)
	if at.After(d.DisplayPreviewAt) {
		d.DisplayPreviewAt = at
	}
}

// UpdateSleep stores the sleep schedule on an InkJoy device after hub sends wifi_sleep.
func (r *DeviceRegistry) UpdateSleep(mac, beginTime, endTime string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	d := r.getOrCreateInkJoy(mac)
	d.SleepBeginTime = beginTime
	d.SleepEndTime = endTime
}

// SetName updates the friendly name for any device.
func (r *DeviceRegistry) SetName(id, name string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	d, ok := r.m[id]
	if !ok {
		return false
	}
	d.Name = name
	return true
}

func (r *DeviceRegistry) SetPortrait(id string, portrait bool) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	d, ok := r.m[id]
	if !ok {
		return false
	}
	d.Portrait = portrait
	return true
}

// SetTransition stores a device's refresh transition; see Device.Transition.
func (r *DeviceRegistry) SetTransition(id, transition string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	d, ok := r.m[id]
	if !ok {
		return false
	}
	d.Transition = transition
	return true
}

// Transition kinds: which set of refresh transitions a panel supports.
const (
	TransitionKindInkJoy   = "inkjoy"   // 10" .bin lo-byte wipes
	TransitionKindInkJoy28 = "inkjoy28" // 28.5"/25.3" per-pixel refresh steps
)

// TransitionKind is the set of refresh transitions this panel supports, or ""
// for none: the Seeed and GooDisplay clones draw PNGs with no transition.
func (d *Device) TransitionKind() string {
	if d.Type != DeviceTypeInkJoy {
		return ""
	}
	switch {
	case d.HardwareModel == inkjoybridge.HardwareModelInkJoy28 || d.Panel == "28.5" || d.Panel == "25.3":
		return TransitionKindInkJoy28
	case d.HardwareModel == inkjoybridge.HardwareModelInkJoy10 || d.Panel == "10":
		return TransitionKindInkJoy
	}
	return ""
}

// inkNames8 names an 8-ink InkJoy palette (paletteInkJoy28Display's order):
// the shared 6, then pale goldenrod and orange.
var inkNames8 = append(append([]string(nil), colorNames...), "pale goldenrod", "orange")

// InkNames lists this device's panel inks in palette-index order; its length
// is the size a ColorOverride must have. For InkJoy it follows the hardware
// model and firmware (inkjoybridge.PanelInkCount).
func (d *Device) InkNames() []string {
	if d.Type == DeviceTypeRemarkable {
		return remarkableInkNames
	}
	if d.Type == DeviceTypeInkJoy && inkjoybridge.PanelInkCount(d.HardwareModel, d.Firmware) == len(inkNames8) {
		return inkNames8
	}
	return colorNames
}

// SessionIDs returns the login session IDs last seen for mac's frame.
func (r *DeviceRegistry) SessionIDs(mac string) (deviceID, uid string, ok bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	d, found := r.m[mac]
	if !found || d.SessionDeviceID == "" || d.SessionUID == "" {
		return "", "", false
	}
	return d.SessionDeviceID, d.SessionUID, true
}

// SetSessionIDs records mac's frame's login session IDs and saves.
func (r *DeviceRegistry) SetSessionIDs(mac, deviceID, uid string) {
	r.mu.Lock()
	d, found := r.m[mac]
	if found {
		d.SessionDeviceID, d.SessionUID = deviceID, uid
	}
	r.mu.Unlock()
	if found {
		_ = r.Save()
	}
}

// UpsertSamsung registers or refreshes a Samsung frame from SSDP discovery.
func (r *DeviceRegistry) UpsertSamsung(found SSDPDevice) *Device {
	r.mu.Lock()
	defer r.mu.Unlock()
	d := r.findSamsungByIPLocked(found.IP)
	if d == nil {
		id := samsungProvisionalRegistryID(found.IP)
		d = &Device{
			ID:     id,
			Type:   DeviceTypeSamsung,
			IP:     found.IP,
			LastIP: found.IP,
			Name:   found.DisplayName(),
		}
		r.m[id] = d
	}
	d.IP = found.IP
	d.LastIP = found.IP
	d.USN = found.USN
	d.Location = found.Location
	applySamsungDisplayProfile(d, found.DisplayProfile())
	d.LastAction = "discover"
	return d
}

// SetSamsungMAC stores the canonical WiFi MAC on a Samsung device.
func (r *DeviceRegistry) SetSamsungMAC(id, mac string) bool {
	norm, ok := normalizeSamsungMAC(mac)
	if !ok {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	d, ok := r.m[id]
	if !ok {
		return false
	}
	d.MDCMAC = norm
	d.MAC = norm
	return true
}

// UpdateSamsungIP updates the reachable IP for a Samsung device.
//
// Only pass an address that has answered MDC: the bridge pushes to it, and an
// asleep frame can't be rediscovered over SSDP, so a wrong address (12 Dec
// 2026: the router, learned from a browser pulling the frame's cache) leaves
// every send failing. Callers verify first: discovery and MAC migration read
// the Wi-Fi MAC over MDC; device.touch probes samsungIPLooksLikeFrame.
func (r *DeviceRegistry) UpdateSamsungIP(id, ip string) bool {
	if ip == "" {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	d, ok := r.m[id]
	if !ok || d.Type != DeviceTypeSamsung {
		return false
	}
	d.IP = ip
	d.LastIP = ip
	return true
}

// RemoveProvisionalSamsung drops an IP-keyed registry entry without a learned MAC.
func (r *DeviceRegistry) RemoveProvisionalSamsung(ip string) {
	if ip == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	pid := samsungProvisionalRegistryID(ip)
	d, ok := r.m[pid]
	if !ok {
		return
	}
	if _, hasMAC := samsungDeviceMAC(d); !hasMAC {
		delete(r.m, pid)
	}
}

// MigrateSamsungToMAC re-keys a Samsung device from IP-based id to MAC-based id.
func (r *DeviceRegistry) MigrateSamsungToMAC(oldID, mac string) *Device {
	norm, ok := normalizeSamsungMAC(mac)
	if !ok {
		return nil
	}
	newID := samsungRegistryID(norm)
	r.mu.Lock()
	defer r.mu.Unlock()

	old := r.m[oldID]
	if old == nil {
		if ip := strings.TrimPrefix(oldID, "samsung:"); strings.Contains(ip, ".") {
			old = r.findSamsungByIPLocked(ip)
		}
	}
	if old == nil {
		for _, d := range r.m {
			if d.Type == DeviceTypeSamsung {
				if m, ok := samsungDeviceMAC(d); ok && m == norm {
					old = d
					break
				}
			}
		}
	}
	if old == nil {
		return nil
	}

	if oldID == newID || old.ID == newID {
		old.MDCMAC = norm
		old.MAC = norm
		return old
	}

	var merged Device
	if existing, ok := r.m[newID]; ok {
		merged = *existing
	} else {
		merged = *old
	}
	if merged.IP == "" {
		merged.IP = old.IP
	}
	if merged.LastIP == "" {
		merged.LastIP = old.LastIP
		if merged.LastIP == "" {
			merged.LastIP = old.IP
		}
	}
	if merged.IP != "" {
		merged.LastIP = merged.IP
	}
	if merged.Name == "" {
		merged.Name = old.Name
	}
	if merged.MDCPin == "" {
		merged.MDCPin = old.MDCPin
	}
	if merged.USN == "" {
		merged.USN = old.USN
	}
	if merged.Location == "" {
		merged.Location = old.Location
	}
	if merged.LastSeen.Before(old.LastSeen) {
		merged.LastSeen = old.LastSeen
	}
	if merged.Battery == 0 && old.Battery > 0 {
		merged.Battery = old.Battery
		merged.PowerSource = old.PowerSource
	}
	merged.ID = newID
	merged.Type = DeviceTypeSamsung
	merged.MDCMAC = norm
	merged.MAC = norm

	delete(r.m, old.ID)
	if oldID != old.ID {
		delete(r.m, oldID)
	}
	r.m[newID] = &merged
	return &merged
}

// SetMDCMAC stores the WiFi MAC used for Samsung WoL / magic wake.
func (r *DeviceRegistry) SetMDCMAC(id, mac string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	d, ok := r.m[id]
	if !ok {
		return false
	}
	if norm, ok := normalizeSamsungMAC(mac); ok {
		d.MDCMAC = norm
		d.MAC = norm
	} else {
		d.MDCMAC = strings.TrimSpace(mac)
	}
	return true
}

// NoteSamsungSlept records a successful sleep command without marking the frame awake.
// deep=true means overnight deep sleep (network standby off; button wake required).
// Network sleep keeps the IP (lease usually stable for hours). Deep sleep clears IP —
// the frame may get a new address when it returns to the LAN.
func (r *DeviceRegistry) NoteSamsungSlept(ip string, deep bool) bool {
	return r.noteSamsungSlept(ip, deep, !deep)
}

// NoteSamsungSleptKeepDeepSticky is network sleep on the frame while leaving
// DeepSleepActive unchanged (USB: deep-sleep setting still applies later on battery;
// only MDC network standby was forced on).
func (r *DeviceRegistry) NoteSamsungSleptKeepDeepSticky(ip string) bool {
	return r.noteSamsungSlept(ip, false, false)
}

func (r *DeviceRegistry) noteSamsungSlept(ip string, deep, clearDeepSticky bool) bool {
	if ip == "" {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	d := r.findSamsungByIPLocked(ip)
	if d == nil {
		return false
	}
	if deep {
		d.LastAction = "mdc_deep_sleep"
		d.DeepSleepActive = true
		if d.IP != "" {
			d.LastIP = d.IP
		}
		d.IP = ""
	} else {
		d.LastAction = "mdc_sleep"
		if clearDeepSticky {
			d.DeepSleepActive = false
		}
	}
	ApplySamsungConnected(d)
	return true
}

// SetSamsungDeepSleep records hub-initiated overnight deep sleep on the device registry.
func (r *DeviceRegistry) SetSamsungDeepSleep(ip string, active bool) bool {
	if ip == "" {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	d := r.findSamsungByIPLocked(ip)
	if d == nil {
		return false
	}
	return setSamsungDeepSleepLocked(d, active)
}

// SetSamsungDeepSleepByID updates deep-sleep flags when the frame IP may already be cleared.
func (r *DeviceRegistry) SetSamsungDeepSleepByID(id string, active bool) bool {
	if id == "" {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	d, ok := r.m[id]
	if !ok || d.Type != DeviceTypeSamsung {
		return false
	}
	return setSamsungDeepSleepLocked(d, active)
}

func setSamsungDeepSleepLocked(d *Device, active bool) bool {
	d.DeepSleepActive = active
	if !active && d.LastAction == "mdc_deep_sleep" {
		d.LastAction = "mdc_sleep"
	}
	return true
}

// TouchSamsung records hub contact from a Samsung frame (HTTP poll, PNG fetch, MDC probe, etc.).
func (r *DeviceRegistry) TouchSamsung(ip, action string) bool {
	if ip == "" {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	d := r.findSamsungByIPLocked(ip)
	if d == nil {
		return false
	}
	d.LastSeen = time.Now()
	d.LastAction = action
	ApplySamsungConnected(d)
	return true
}

// UpdateSamsungBattery stores MDC battery telemetry for a registered Samsung frame.
func (r *DeviceRegistry) UpdateSamsungBattery(ip string, percent int, powerSource string) bool {
	if ip == "" {
		return false
	}
	if percent < 0 {
		percent = 0
	} else if percent > 100 {
		percent = 100
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	d := r.findSamsungByIPLocked(ip)
	if d == nil {
		return false
	}
	d.Battery = percent
	d.PowerSource = powerSource
	d.LastSeen = time.Now()
	d.LastAction = "mdc_battery"
	ApplySamsungConnected(d)
	return true
}

// deviceDisplayLabel returns the same label the web UI shows for sorting.
func deviceDisplayLabel(d Device) string {
	if s := strings.TrimSpace(d.Name); s != "" {
		return s
	}
	if d.Type == DeviceTypeInkJoy && d.MAC != "" {
		return d.MAC
	}
	if d.IP != "" {
		return d.IP
	}
	return d.ID
}

func deviceLess(a, b Device) bool {
	la, lb := strings.ToLower(deviceDisplayLabel(a)), strings.ToLower(deviceDisplayLabel(b))
	if la != lb {
		return la < lb
	}
	if a.Type != b.Type {
		return a.Type < b.Type
	}
	return a.ID < b.ID
}

// List returns a snapshot of all known devices sorted by display name, then id.
func (r *DeviceRegistry) Delete(id string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.m[id]; !ok {
		return false
	}
	delete(r.m, id)
	return true
}

func (r *DeviceRegistry) List() []Device {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]Device, 0, len(r.m))
	for _, d := range r.m {
		out = append(out, *d)
	}
	sort.Slice(out, func(i, j int) bool { return deviceLess(out[i], out[j]) })
	return out
}

// Save persists the registry to {dir}/devices.json.
func (r *DeviceRegistry) Save() error {
	r.mu.RLock()
	snapshot := make([]*Device, 0, len(r.m))
	for _, d := range r.m {
		cp := *d
		cp.Connected = false
		snapshot = append(snapshot, &cp)
	}
	r.mu.RUnlock()

	b, err := json.MarshalIndent(snapshot, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(filepath.Join(r.dir, "devices.json"), b, 0644)
}

// writeFileAtomic replaces path with data via a temp file in the same
// directory and a rename, so a process killed mid-save (a deploy's restart
// did, leaving a 0-byte devices.json) leaves the old file, never a truncated
// one. Each call has its own temp file, so concurrent saves can't interleave.
func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	f, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Chmod(tmp, perm)
	}
	if err == nil {
		err = os.Rename(tmp, path)
	}
	if err != nil {
		os.Remove(tmp)
	}
	return err
}

// Load restores the registry from {dir}/devices.json (if it exists).
func (r *DeviceRegistry) Load() error {
	data, err := os.ReadFile(filepath.Join(r.dir, "devices.json"))
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	var devs []*Device
	if err := json.Unmarshal(data, &devs); err != nil {
		return err
	}
	// Overrides used to be stored in devices.json as color_override.
	var legacyRows []struct {
		ID            string       `json:"id"`
		ColorOverride []PaletteRGB `json:"color_override"`
	}
	_ = json.Unmarshal(data, &legacyRows)
	legacy := map[string][]PaletteRGB{}
	for _, l := range legacyRows {
		if l.ID != "" && l.ColorOverride != nil {
			legacy[l.ID] = l.ColorOverride
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	// Even if writing the file fails, the seeded overrides stay in memory.
	seedErr := r.seedColorOverridesLocked(legacy)
	for _, d := range devs {
		d.Connected = false
		migrateDevice(d)
		if d.Type == DeviceTypeSamsung {
			// Scrub awake proof so the UI does not show phantom "active". Keep IP and
			// LastIP: network-sleep wake needs an address for WoL/magic packet.
			if samsungActionProvesAwake(d.LastAction) {
				d.LastAction = ""
			}
			if d.LastIP == "" && d.IP != "" {
				d.LastIP = d.IP
			}
		}
		r.m[d.ID] = d
	}
	if seedErr != nil {
		return fmt.Errorf("seed %s: %w", colorOverridesFile, seedErr)
	}
	return nil
}

// ImportInkJoyFrom copies InkJoy devices from another registry directory (typically
// the hub data_dir) into this one. Existing IDs are left unchanged. Returns the
// number of devices imported.
func (r *DeviceRegistry) ImportInkJoyFrom(hubDir string) (int, error) {
	return r.importDevicesFrom(hubDir, DeviceTypeInkJoy)
}

// ImportSamsungFrom copies Samsung devices from another registry directory.
func (r *DeviceRegistry) ImportSamsungFrom(hubDir string) (int, error) {
	return r.importDevicesFrom(hubDir, DeviceTypeSamsung)
}

func (r *DeviceRegistry) importDevicesFrom(hubDir string, kind DeviceType) (int, error) {
	if strings.TrimSpace(hubDir) == "" {
		return 0, nil
	}
	other := NewDeviceRegistry(hubDir)
	if err := other.Load(); err != nil {
		return 0, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	n := 0
	for _, d := range other.List() {
		if d.Type != kind {
			continue
		}
		if _, ok := r.m[d.ID]; ok {
			continue
		}
		cp := d
		cp.Connected = false
		cp.bridgeID = ""
		r.m[d.ID] = &cp
		n++
	}
	return n, nil
}

func migrateDevice(d *Device) {
	if d.ID == "" && d.MAC != "" {
		d.ID = d.MAC
	}
	if d.Type == "" {
		if strings.HasPrefix(d.ID, "samsung:") {
			d.Type = DeviceTypeSamsung
			suffix := strings.TrimPrefix(d.ID, "samsung:")
			if d.IP == "" {
				if mac, ok := normalizeSamsungMAC(suffix); ok {
					d.MDCMAC = mac
					d.MAC = mac
				} else if strings.Contains(suffix, ".") {
					d.IP = suffix
				}
			}
		} else {
			d.Type = DeviceTypeInkJoy
			if d.MAC == "" {
				d.MAC = d.ID
			}
		}
	}
}

func (r *DeviceRegistry) getOrCreateInkJoy(mac string) *Device {
	id := inkjoyID(mac)
	d, ok := r.m[id]
	if !ok {
		d = &Device{ID: id, Type: DeviceTypeInkJoy, MAC: mac}
		r.m[id] = d
	}
	return d
}

// SamsungFrameID returns the samsung store key for a device (MAC when known, else legacy IP dash form).
func SamsungFrameID(dev *Device) string {
	if mac, ok := samsungDeviceMAC(dev); ok {
		return samsungMACFrameID(mac)
	}
	if dev.IP != "" {
		return ipToLegacyFrameID(dev.IP)
	}
	return strings.TrimPrefix(dev.ID, "samsung:")
}

func frameIDToIP(frameID string) string {
	if strings.Count(frameID, "-") == 3 && !strings.Contains(frameID, "/") {
		return strings.ReplaceAll(frameID, "-", ".")
	}
	return ""
}
