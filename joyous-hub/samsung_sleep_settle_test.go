package main

import (
	"context"
	"sync/atomic"
	"testing"
	"time"
)

// A push right after sleep_now must wait while the frame still answers MDC
// (it is shutting down and would drop the new image), and go ahead as soon as
// it stops answering.
func TestWaitOutRecentSleep(t *testing.T) {
	var up atomic.Bool
	up.Store(true)
	oldAns, oldWin, oldPoll := mdcFrameAnswers, mdcSleepSettleWindow, mdcSleepSettlePoll
	mdcFrameAnswers = func(string) bool { return up.Load() }
	mdcSleepSettleWindow, mdcSleepSettlePoll = 2*time.Second, 20*time.Millisecond
	const ip = "192.0.2.10"
	t.Cleanup(func() {
		mdcFrameAnswers, mdcSleepSettleWindow, mdcSleepSettlePoll = oldAns, oldWin, oldPoll
		mdcLastSleepMu.Lock()
		delete(mdcLastSleep, ip)
		mdcLastSleepMu.Unlock()
	})
	wait := func() time.Duration {
		t.Helper()
		start := time.Now()
		if err := waitOutRecentSleep(context.Background(), ip); err != nil {
			t.Fatal(err)
		}
		return time.Since(start)
	}

	if d := wait(); d > 50*time.Millisecond {
		t.Fatalf("waited %v without a recent sleep", d)
	}

	// Recent sleep; the frame drops off after ~300ms.
	noteMDCSleepSent(ip)
	time.AfterFunc(300*time.Millisecond, func() { up.Store(false) })
	if d := wait(); d < 250*time.Millisecond || d > time.Second {
		t.Fatalf("waited %v; want until the frame stopped answering (~300ms)", d)
	}

	// That sleep has been waited out: the frame was woken and is up again, so
	// the next push within the window must not wait for it a second time.
	up.Store(true)
	if d := wait(); d > 50*time.Millisecond {
		t.Fatalf("waited %v for a sleep already waited out", d)
	}

	// Sleep ignored (frame stays up): give up at the settle window.
	up.Store(true)
	noteMDCSleepSent(ip)
	if d := wait(); d < 1900*time.Millisecond || d > 3*time.Second {
		t.Fatalf("waited %v; want the settle window (2s)", d)
	}

	// Cancelled send stops waiting.
	noteMDCSleepSent(ip)
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if err := waitOutRecentSleep(ctx, ip); err == nil {
		t.Fatal("want context error")
	}
}
