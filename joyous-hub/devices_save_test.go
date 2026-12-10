package main

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// Saves go through a temp file and a rename: concurrent saves always leave a
// devices.json that loads, and no temp files behind.
func TestDeviceRegistrySaveAtomic(t *testing.T) {
	dir := t.TempDir()
	reg := NewDeviceRegistry(dir)
	for _, mac := range []string{"AABBCCDDEE01", "AABBCCDDEE02", "AABBCCDDEE03"} {
		reg.MarkConnected(mac)
	}
	var wg sync.WaitGroup
	for range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := reg.Save(); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()

	loaded := NewDeviceRegistry(dir)
	if err := loaded.Load(); err != nil {
		t.Fatalf("devices.json doesn't load after concurrent saves: %v", err)
	}
	if n := len(loaded.List()); n != 3 {
		t.Fatalf("loaded %d devices, want 3", n)
	}
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if strings.Contains(e.Name(), ".tmp") {
			t.Fatalf("temp file left behind: %s", e.Name())
		}
	}
	if info, err := os.Stat(filepath.Join(dir, "devices.json")); err != nil || info.Mode().Perm() != 0644 {
		t.Fatalf("devices.json mode %v err %v", info.Mode().Perm(), err)
	}
}

// A failed save leaves the previous devices.json intact.
func TestWriteFileAtomicKeepsOldFileOnFailure(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "devices.json")
	if err := writeFileAtomic(path, []byte(`["old"]`), 0644); err != nil {
		t.Fatal(err)
	}
	// Renaming onto a directory fails after the temp file is written.
	if err := writeFileAtomic(dir, []byte("new"), 0644); err == nil {
		t.Fatal("rename onto a directory succeeded")
	}
	if b, _ := os.ReadFile(path); string(b) != `["old"]` {
		t.Fatalf("devices.json now %q", b)
	}
	entries, _ := os.ReadDir(filepath.Dir(dir))
	for _, e := range entries {
		if strings.Contains(e.Name(), ".tmp-") {
			t.Fatalf("temp file left behind after failure: %s", e.Name())
		}
	}
}
