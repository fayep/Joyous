package inkjoybridge

import "testing"

func TestPanelInkCount(t *testing.T) {
	for _, c := range []struct {
		model    int
		firmware string
		want     int
	}{
		{HardwareModelInkJoy28, "1.3.7", 8},
		{HardwareModelInkJoy28, "M H:3 F:1.3.8 B:72", 8},
		{HardwareModelInkJoy28, "", 8},
		{HardwareModelInkJoy10, "1.1.0", 6},
		{HardwareModelInkJoy10, "M H:2 F:1.1.0", 6},
		{HardwareModelSeeed, "1.0.0", 6},
		{0, "", 6},
	} {
		if got := PanelInkCount(c.model, c.firmware); got != c.want {
			t.Errorf("PanelInkCount(%d, %q) = %d, want %d", c.model, c.firmware, got, c.want)
		}
	}
}

// A firmware-gated row applies from its version on, in both Firmware forms.
func TestPanelInkCountFirmwareGate(t *testing.T) {
	saved := inkSets[HardwareModelInkJoy10]
	t.Cleanup(func() { inkSets[HardwareModelInkJoy10] = saved })
	inkSets[HardwareModelInkJoy10] = append(saved, struct {
		minFirmware string
		inks        int
	}{"1.4.0", 8})

	for fw, want := range map[string]int{
		"1.3.9":              6,
		"1.4.0":              8,
		"1.10.0":             8,
		"M H:2 F:1.3.12 B:7": 6,
		"M H:2 F:1.4.1":      8,
		"":                   6,
	} {
		if got := PanelInkCount(HardwareModelInkJoy10, fw); got != want {
			t.Errorf("10\" firmware %q: %d inks, want %d", fw, got, want)
		}
	}
}

// The 10" takes IJI3 plays from 1.5.3, in both Firmware forms; other models,
// older and unknown firmware get the raw .bin.
func TestInkJoy10TakesIJI3(t *testing.T) {
	for _, c := range []struct {
		model    int
		firmware string
		want     bool
	}{
		{HardwareModelInkJoy10, "1.5.3", true},
		{HardwareModelInkJoy10, "1.10.0", true},
		{HardwareModelInkJoy10, "M H:2 F:1.5.3 B:V1.1", true},
		{HardwareModelInkJoy10, "1.5.2", false},
		{HardwareModelInkJoy10, "M H:2 F:1.1.0", false},
		{HardwareModelInkJoy10, "", false},
		{HardwareModelInkJoy28, "1.5.3", false},
		{9, "1.5.3", false},
	} {
		if got := InkJoy10TakesIJI3(c.model, c.firmware); got != c.want {
			t.Errorf("InkJoy10TakesIJI3(%d, %q) = %v, want %v", c.model, c.firmware, got, c.want)
		}
	}
}
