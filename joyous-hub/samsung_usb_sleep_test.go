package main

import (
	"testing"
	"time"
)

func withUSBSleep(t *testing.T, usb bool, idle time.Duration) {
	t.Helper()
	oldIdle, oldFn := samsungUSBSleepIdle, samsungPowerOnUSB
	samsungUSBSleepIdle = idle
	samsungPowerOnUSB = func(string, string) bool { return usb }
	t.Cleanup(func() { samsungUSBSleepIdle, samsungPowerOnUSB = oldIdle, oldFn })
}

func TestHoldSleepOnUSBWaitsForIdle(t *testing.T) {
	withUSBSleep(t, true, 150*time.Millisecond)
	ip := "198.51.100.10"
	seq := bumpSleepAfterPushSeq(ip)
	start := time.Now()
	if !holdSleepOnUSB(ip, "", seq, start) {
		t.Fatal("not superseded: should sleep")
	}
	if waited := time.Since(start); waited < 140*time.Millisecond {
		t.Fatalf("on USB the sleep should wait out the idle period, waited %v", waited)
	}
}

func TestHoldSleepOnUSBSupersededBySend(t *testing.T) {
	withUSBSleep(t, true, 200*time.Millisecond)
	ip := "198.51.100.11"
	seq := bumpSleepAfterPushSeq(ip)
	go func() {
		time.Sleep(50 * time.Millisecond)
		bumpSleepAfterPushSeq(ip) // a newer send
	}()
	if holdSleepOnUSB(ip, "", seq, time.Now()) {
		t.Fatal("a newer send during the hold must cancel this sleep")
	}
}

func TestHoldSleepOnBatteryDoesNotWait(t *testing.T) {
	withUSBSleep(t, false, time.Hour)
	ip := "198.51.100.12"
	seq := bumpSleepAfterPushSeq(ip)
	start := time.Now()
	if !holdSleepOnUSB(ip, "", seq, start) || time.Since(start) > 50*time.Millisecond {
		t.Fatal("on battery the configured delay stands")
	}
}
