package main

import (
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// colorOverridesFile holds the per-device ink palette overrides. Only the hub
// process reads or writes it (see DeviceRegistry.OwnColorOverrides). It is kept
// out of devices.json on purpose: bridges load and save their own copies of the
// device list, and when a bridge's data dir pointed at the hub's, every bridge
// restart wrote its stale copy over devices.json and erased overrides saved
// since it started.
const colorOverridesFile = "color_overrides.json"

// OwnColorOverrides makes this registry the owner of the colour overrides: it
// loads them from color_overrides.json and writes every change back there.
// Only the hub calls it, before Load. Registries that don't own the overrides
// (the bridges) never read or write the file.
func (r *DeviceRegistry) OwnColorOverrides() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.ownsColorOverrides = true
	data, err := os.ReadFile(filepath.Join(r.dir, colorOverridesFile))
	if os.IsNotExist(err) {
		return nil // seeded from devices.json's legacy field by Load
	}
	if err != nil {
		return err
	}
	m := map[string][]PaletteRGB{}
	if err := json.Unmarshal(data, &m); err != nil {
		return fmt.Errorf("%s: %w", colorOverridesFile, err)
	}
	r.colorOverrides = m
	r.colorOverridesLoaded = true
	return nil
}

// colorOverrideKey is where device id's override is stored: a target that
// shares a panel with another device uses that device's (a reMarkable's sleep
// screen uses its tablet's, see remarkableTarget), so one panel has one
// calibration however many ways it can be sent to.
func colorOverrideKey(id string) string {
	tabletID, _ := remarkableTarget(id)
	return tabletID
}

// ColorOverride is device id's ink palette override, or nil when it follows
// the standard palette.
func (r *DeviceRegistry) ColorOverride(id string) []PaletteRGB {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return slices.Clone(r.colorOverrides[colorOverrideKey(id)])
}

// SetColorOverride stores (or, if palette is nil, clears) device id's ink
// palette override and, on the owning registry, writes color_overrides.json
// before returning. It reports false if the device isn't registered.
func (r *DeviceRegistry) SetColorOverride(id string, palette []PaletteRGB) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.m[id]; !ok {
		return false, nil
	}
	if r.colorOverrides == nil {
		r.colorOverrides = map[string][]PaletteRGB{}
	}
	id = colorOverrideKey(id)
	prev, had := r.colorOverrides[id]
	if palette == nil {
		delete(r.colorOverrides, id)
	} else {
		r.colorOverrides[id] = slices.Clone(palette)
	}
	if err := r.saveColorOverridesLocked(); err != nil {
		if had {
			r.colorOverrides[id] = prev
		} else {
			delete(r.colorOverrides, id)
		}
		return true, err
	}
	return true, nil
}

// seedColorOverridesLocked moves overrides still stored in devices.json (the
// old home of the field) into color_overrides.json, once: only when the owning
// registry found no color_overrides.json.
func (r *DeviceRegistry) seedColorOverridesLocked(legacy map[string][]PaletteRGB) error {
	if !r.ownsColorOverrides || r.colorOverridesLoaded {
		return nil
	}
	r.colorOverridesLoaded = true
	if len(legacy) == 0 {
		return nil
	}
	if r.colorOverrides == nil {
		r.colorOverrides = map[string][]PaletteRGB{}
	}
	for id, p := range legacy {
		r.colorOverrides[id] = p
	}
	return r.saveColorOverridesLocked()
}

// saveColorOverridesLocked writes color_overrides.json atomically (temp file +
// rename), so a crash mid-write can't leave it truncated.
func (r *DeviceRegistry) saveColorOverridesLocked() error {
	if !r.ownsColorOverrides {
		return nil
	}
	b, err := json.MarshalIndent(r.colorOverrides, "", "  ")
	if err != nil {
		return err
	}
	path := filepath.Join(r.dir, colorOverridesFile)
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// bridgeRegistryDir is where a bridge keeps its own devices.json. A bridge must
// never write the hub's devices.json, so when its data dir is the hub's (the
// same directory, however the paths are spelled) it uses a subdirectory instead.
func bridgeRegistryDir(dataDir, hubDataDir, bridge string) string {
	if sameDir(dataDir, hubDataDir) {
		dir := filepath.Join(dataDir, bridge+"-bridge")
		log.Printf("warn: %s-bridge data dir %s is the hub's; keeping the bridge's device list in %s", bridge, dataDir, dir)
		return dir
	}
	return dataDir
}

// sameDir reports whether a and b name the same existing directory (so it
// catches /…/photoframe vs /…/PhotoFrame on a case-insensitive volume).
func sameDir(a, b string) bool {
	if strings.TrimSpace(a) == "" || strings.TrimSpace(b) == "" {
		return false
	}
	ai, err := os.Stat(a)
	if err != nil {
		return false
	}
	bi, err := os.Stat(b)
	if err != nil {
		return false
	}
	return os.SameFile(ai, bi)
}
