package main

import (
	"testing"

	"joyous-hub/protocol"
)

func TestInkJoySendRetryOnLogin(t *testing.T) {
	h := buildTestHub(t)
	retry := NewInkJoySendRetry(h)
	h.inkjoyRetry = retry
	var resent int
	retry.SetResender(func(entry *inkjoyRetryEntry) error {
		resent++
		return nil
	})

	send := h.sendDelivery.Register("AABBCCDDEEFF", "img1")
	retry.TrackFromBridge(send.ID, "AABBCCDDEEFF", "img1", inkjoyPlayFile{URL: "http://hub/inkjoy/AABBCCDDEEFF/img1.png"})

	retry.OnDeviceLogin("AABBCCDDEEFF")
	if resent < 1 {
		t.Fatalf("expected retry publish on login, got %d", resent)
	}
}

func TestInkJoySendRetryCompleteClears(t *testing.T) {
	h := buildTestHub(t)
	h.inkjoyRetry = NewInkJoySendRetry(h)

	send := h.sendDelivery.Register("AABBCCDDEEFF", "img1")
	h.sendDelivery.BindInkJoy(send.ID, "msg-1")
	h.inkjoyRetry.Track(send.ID, "AABBCCDDEEFF", "img1", "")

	h.inkjoyRetry.OnPlayAck("msg-1", inkjoyAckComplete)

	if h.inkjoyRetry.Attempts(send.ID) != 0 {
		t.Fatalf("expected retry cleared, attempts=%d", h.inkjoyRetry.Attempts(send.ID))
	}
	d := h.sendDelivery.Get(send.ID)
	if d == nil || d.Status != sendStatusDelivered {
		t.Fatalf("status: %+v", d)
	}
}

func TestInkJoySendRetryInterruptUnbindsMsgid(t *testing.T) {
	h := buildTestHub(t)
	h.inkjoyRetry = NewInkJoySendRetry(h)

	send := h.sendDelivery.Register("AABBCCDDEEFF", "img1")
	h.sendDelivery.BindInkJoy(send.ID, "msg-1")
	h.inkjoyRetry.Track(send.ID, "AABBCCDDEEFF", "img1", "")

	h.inkjoyRetry.OnPlayAck("msg-1", inkjoyAckInterrupted)

	if got := h.sendDelivery.InkJoyMsgid(send.ID); got != "" {
		t.Fatalf("interrupt should unbind msgid, got %q", got)
	}
	if h.inkjoyRetry.Attempts(send.ID) == 0 {
		t.Fatal("expected retry still pending after interrupt")
	}
}

func TestInkJoySendRetryAckTimeoutUnbindsMsgid(t *testing.T) {
	h := buildTestHub(t)
	retry := NewInkJoySendRetry(h)
	h.inkjoyRetry = retry
	var resent bool
	retry.SetResender(func(entry *inkjoyRetryEntry) error {
		resent = true
		return nil
	})

	send := h.sendDelivery.Register("AABBCCDDEEFF", "img1")
	h.sendDelivery.BindInkJoy(send.ID, "msg-1")
	retry.TrackFromBridge(send.ID, "AABBCCDDEEFF", "img1", inkjoyPlayFile{URL: "http://hub/inkjoy/AABBCCDDEEFF/img1.png"})

	retry.onAckTimeout(send.ID)

	if got := h.sendDelivery.InkJoyMsgid(send.ID); got != "" {
		t.Fatalf("timeout should unbind msgid for a fresh play, got %q", got)
	}
	if !resent {
		t.Fatal("expected resend on ack timeout")
	}
}

func TestInkJoyDeviceAdapterLoginTriggersRetry(t *testing.T) {
	h := buildTestHub(t)
	retry := NewInkJoySendRetry(h)
	h.inkjoyRetry = retry
	var resent bool
	retry.SetResender(func(entry *inkjoyRetryEntry) error {
		resent = true
		return nil
	})
	adapter := &inkjoyDeviceAdapter{reg: h.devices, retry: retry}

	send := h.sendDelivery.Register("AABBCCDDEEFF", "img1")
	retry.TrackFromBridge(send.ID, "AABBCCDDEEFF", "img1", inkjoyPlayFile{URL: "http://hub/inkjoy/AABBCCDDEEFF/img1.png"})

	adapter.OnDeviceLogin("AABBCCDDEEFF")
	if !resent {
		t.Fatal("login should requeue pending play")
	}
}

func TestInkJoySendRetryProgressResetsTimeout(t *testing.T) {
	h := buildTestHub(t)
	h.inkjoyRetry = NewInkJoySendRetry(h)

	send := h.sendDelivery.Register("AABBCCDDEEFF", "img1")
	h.sendDelivery.BindInkJoy(send.ID, "msg-1")
	h.inkjoyRetry.Track(send.ID, "AABBCCDDEEFF", "img1", "")

	h.inkjoyRetry.OnPlayAck("msg-1", inkjoyProgressFirst)
	if h.inkjoyRetry.Attempts(send.ID) != 1 {
		t.Fatalf("progress should not increment attempts, got %d", h.inkjoyRetry.Attempts(send.ID))
	}
}

func TestInkJoySendRetryBridgeBindNotifiesHub(t *testing.T) {
	h := buildTestHub(t)
	retry := NewInkJoySendRetry(h)
	var got []protocol.SendCompletePayload
	retry.SetSendCompleteNotifier(func(body protocol.SendCompletePayload) {
		got = append(got, body)
	})
	h.sendDelivery.BindInkJoy("bridge-send", "msg-1")
	retry.TrackFromBridge("bridge-send", "AABBCCDDEEFF", "img1", inkjoyPlayFile{URL: "http://hub/inkjoy/AABBCCDDEEFF/img1.png"})

	retry.OnPlayAck("msg-1", inkjoyProgressFirst)
	retry.OnPlayAck("msg-1", inkjoyAckComplete)

	if len(got) != 2 {
		t.Fatalf("notifications=%d want 2", len(got))
	}
	if got[0].Phase != "downloading" || got[1].Phase != "delivered" {
		t.Fatalf("phases: %+v", got)
	}
}

// In the bridge the send is never registered in its own delivery tracker
// (the hub registers it), only bound to the play msgid. A frame that never
// acks, or reconnects, must still get the play again.
func TestInkJoySendRetryBridgeUnregisteredSendRetries(t *testing.T) {
	h := buildTestHub(t)
	retry := NewInkJoySendRetry(h)
	var resent int
	retry.SetResender(func(entry *inkjoyRetryEntry) error {
		resent++
		return nil
	})
	h.sendDelivery.BindInkJoy("hub-send", "msg-1")
	retry.TrackFromBridge("hub-send", "AABBCCDDEEFF", "img1", inkjoyPlayFile{URL: "http://hub/inkjoy/AABBCCDDEEFF/img1.png"})

	retry.onAckTimeout("hub-send")
	if resent != 1 {
		t.Fatalf("ack timeout: resent=%d want 1", resent)
	}
	retry.OnDeviceLogin("AABBCCDDEEFF")
	if resent != 2 {
		t.Fatalf("login: resent=%d want 2", resent)
	}
	retry.OnPlayAck(h.sendDelivery.InkJoyMsgid("hub-send"), inkjoyAckComplete)
}

// The bridge still gives up after the attempt limit.
func TestInkJoySendRetryBridgeGivesUp(t *testing.T) {
	h := buildTestHub(t)
	retry := NewInkJoySendRetry(h)
	var resent int
	retry.SetResender(func(entry *inkjoyRetryEntry) error {
		resent++
		// As bridgeDeliverInkJoyImage does on every publish.
		retry.TrackFromBridge(entry.sendID, entry.deviceID, entry.imageID, *entry.play)
		return nil
	})
	retry.TrackFromBridge("hub-send", "AABBCCDDEEFF", "img1", inkjoyPlayFile{URL: "http://hub/inkjoy/AABBCCDDEEFF/img1.png"})
	for range inkjoySendMaxAttempts + 3 {
		retry.onAckTimeout("hub-send")
	}
	if resent != inkjoySendMaxAttempts-1 {
		t.Fatalf("resent=%d want %d", resent, inkjoySendMaxAttempts-1)
	}
	if retry.Attempts("hub-send") != 0 {
		t.Fatal("expected the send dropped after the attempt limit")
	}
}

// A bridge retry plays the file the first play pointed at: the frame is sent
// to the same cached render, not a new one (a re-render on retry crashed the
// bridge on 15 Dec 2026).
func TestInkJoyBridgeRetryReplaysSamePlayFile(t *testing.T) {
	h := buildTestHub(t)
	retry := NewInkJoySendRetry(h)
	var got []inkjoyPlayFile
	retry.SetResender(func(e *inkjoyRetryEntry) error {
		got = append(got, *e.play)
		return nil
	})
	play := inkjoyPlayFile{URL: "http://hub/inkjoy/AABBCCDDEEFF/img1.png", Size: 450041, Hash: "abc"}
	retry.TrackFromBridge("s1", "AABBCCDDEEFF", "img1", play)
	retry.doRetry(retry.pending["s1"])
	if len(got) != 1 || got[0] != play {
		t.Fatalf("retried %+v, want %+v", got, play)
	}
}

// When the bridge has retried a play, an ack of either play completes the
// send: retries stop and the other play's ack is not reported again.
func TestInkJoyBridgeAckOfEitherPlayCompletesSend(t *testing.T) {
	for _, acked := range []string{"msg-1", "msg-2"} {
		delivery := NewSendDeliveryTracker()
		retry := NewInkJoySendRetry(&Hub{sendDelivery: delivery})
		retry.SetResender(func(*inkjoyRetryEntry) error { return nil })
		var delivered int
		retry.SetSendCompleteNotifier(func(b protocol.SendCompletePayload) {
			if b.Phase == "delivered" {
				delivered++
			}
		})
		play := inkjoyPlayFile{URL: "http://hub/inkjoy/AABBCCDDEEFF/img1.png"}
		delivery.BindInkJoy("s1", "msg-1")
		retry.TrackFromBridge("s1", "AABBCCDDEEFF", "img1", play)
		// The retry: a fresh msgid for the same file.
		delivery.UnbindInkJoy("s1")
		delivery.BindInkJoy("s1", "msg-2")
		retry.TrackFromBridge("s1", "AABBCCDDEEFF", "img1", play)

		retry.OnPlayAck(acked, inkjoyAckComplete)
		if n := retry.Attempts("s1"); n != 0 {
			t.Fatalf("ack of %s: retries still pending (attempts=%d)", acked, n)
		}
		retry.OnPlayAck("msg-1", inkjoyAckComplete)
		retry.OnPlayAck("msg-2", inkjoyAckComplete)
		if delivered != 1 {
			t.Fatalf("ack of %s: delivered reported %d times", acked, delivered)
		}
	}
}
