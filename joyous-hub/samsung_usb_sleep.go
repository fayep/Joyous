package main

import "time"

// On USB power a sleep after every send saves almost nothing, and a run of
// sends then becomes a run of sleep/wake cycles: on 13 Dec 2026 the lounge
// took 11 in 16 minutes and then dropped off Wi-Fi entirely (ARP incomplete,
// no answer to wake-on-LAN or MDC wake) until its power button was pressed.
// So on USB the sleep after a send waits until samsungUSBSleepIdle has passed
// with no newer send; on battery the configured delay stands.
var samsungUSBSleepIdle = 5 * time.Minute

// samsungPowerOnUSB reports whether the frame says it is on USB power.
var samsungPowerOnUSB = func(ip, pin string) bool {
	bat, err := QueryMDCBatteryLevel(ip, pin)
	return err == nil && bat.BatteryOK && samsungOnUSBPower(bat.PowerSource)
}

// holdSleepOnUSB is called by a sleep-after-send timer once its own delay is
// up. On USB it waits until samsungUSBSleepIdle after scheduled; it returns
// false if a newer send superseded the timer meanwhile.
func holdSleepOnUSB(ip, pin string, seq uint64, scheduled time.Time) bool {
	if currentSleepAfterPushSeq(ip) != seq {
		return false
	}
	remaining := samsungUSBSleepIdle - time.Since(scheduled)
	if remaining <= 0 || !samsungPowerOnUSB(ip, pin) {
		return true
	}
	logOutbound("mdc sleep held ip=%s — usb power, sleeping %s after the last send", ip, samsungUSBSleepIdle)
	time.Sleep(remaining)
	return currentSleepAfterPushSeq(ip) == seq
}
