package main

import (
	"testing"
	"time"

	"joyous-hub/protocol"
)

func TestApplySamsungDeviceTouchIgnoresHubClientIP(t *testing.T) {
	h := buildTestHub(t)
	h.hubIP = "192.168.51.7"
	d := h.devices.UpsertSamsung(SSDPDevice{IP: "192.168.50.221", Server: "Samsung MDC"})

	applySamsungDeviceTouch(h, d.ID, protocol.DeviceTouchBody{
		Action:   "png",
		ClientIP: "192.168.51.7", // hub/bridge ProbeSamsungHubURL
	})

	got, ok := h.devices.Get(d.ID)
	if !ok {
		t.Fatal("device missing")
	}
	if got.IP != "192.168.50.221" {
		t.Fatalf("IP overwritten to hub address: got %q", got.IP)
	}
}

// stubSamsungFrameProbe makes samsungIPLooksLikeFrame answer from frames
// instead of dialling the network.
func stubSamsungFrameProbe(t *testing.T, frames ...string) {
	t.Helper()
	old := samsungIPLooksLikeFrame
	notFrameMu.Lock()
	notFrameUntil = map[string]time.Time{}
	notFrameMu.Unlock()
	samsungIPLooksLikeFrame = func(ip string) bool {
		for _, f := range frames {
			if ip == f {
				return true
			}
		}
		return false
	}
	t.Cleanup(func() { samsungIPLooksLikeFrame = old })
}

// A browser or curl fetching the frame's cache through the router (12 Dec
// 2026: 192.168.51.1) must not become the push target.
func TestApplySamsungDeviceTouchIgnoresNonFrameClient(t *testing.T) {
	stubSamsungFrameProbe(t, "192.168.50.221")
	h := buildTestHub(t)
	d := h.devices.UpsertSamsung(SSDPDevice{IP: "192.168.50.221", Server: "Samsung MDC"})

	applySamsungDeviceTouch(h, d.ID, protocol.DeviceTouchBody{Action: "png", ClientIP: "192.168.51.1"})

	got, _ := h.devices.Get(d.ID)
	if got.IP != "192.168.50.221" {
		t.Fatalf("IP overwritten by a non-frame client: got %q", got.IP)
	}
}

func TestApplySamsungDeviceTouchLearnsClientIP(t *testing.T) {
	stubSamsungFrameProbe(t, "192.168.50.221")
	h := buildTestHub(t)
	d := h.devices.UpsertSamsung(SSDPDevice{IP: "192.168.50.108", Server: "Samsung MDC"})
	h.devices.mu.Lock()
	h.devices.m[d.ID].LastSeen = time.Now().Add(-time.Hour)
	h.devices.m[d.ID].IP = "" // deep-sleep cleared IP
	h.devices.mu.Unlock()

	applySamsungDeviceTouch(h, d.ID, protocol.DeviceTouchBody{
		Action:   "content.json",
		ClientIP: "192.168.50.221",
	})

	got, ok := h.devices.Get(d.ID)
	if !ok {
		t.Fatal("device missing")
	}
	if got.IP != "192.168.50.221" {
		t.Fatalf("IP=%q want 192.168.50.221", got.IP)
	}
	if got.LastAction != "content.json" {
		t.Fatalf("LastAction=%q want content.json", got.LastAction)
	}
	ApplySamsungConnected(got)
	if !got.Connected {
		t.Fatal("frame should be active after device.touch")
	}
}

func TestApplySamsungDeviceTouchPNGCancelsSleepSeq(t *testing.T) {
	h := buildTestHub(t)
	d := h.devices.UpsertSamsung(SSDPDevice{IP: "192.168.1.108", Server: "Samsung MDC"})
	seqBefore := bumpSleepAfterPushSeq(d.IP)
	applySamsungDeviceTouch(h, d.ID, protocol.DeviceTouchBody{
		Action:   "png",
		ClientIP: d.IP,
	})
	if currentSleepAfterPushSeq(d.IP) == seqBefore {
		t.Fatal("png pull should bump sleep-after-push seq")
	}
}

// A non-frame client is probed once, then remembered: later pulls from it
// don't block the bridge on another MDC probe.
func TestSamsungClientIsFrameCachesNegatives(t *testing.T) {
	stubSamsungFrameProbe(t, "192.168.50.221")
	probes := 0
	inner := samsungIPLooksLikeFrame
	samsungIPLooksLikeFrame = func(ip string) bool { probes++; return inner(ip) }
	for range 3 {
		if samsungClientIsFrame("192.168.51.1") {
			t.Fatal("router reported as the frame")
		}
	}
	if probes != 1 {
		t.Fatalf("probed %d times, want 1", probes)
	}
	if !samsungClientIsFrame("192.168.50.221") {
		t.Fatal("frame not recognised")
	}
}
