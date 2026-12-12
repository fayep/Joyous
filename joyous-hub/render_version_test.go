package main

import (
	"os"
	"path/filepath"
	"strconv"
	"testing"
)

func TestEnsureRenderVersion(t *testing.T) {
	s := NewImageStore(t.TempDir())
	render := filepath.Join(s.cacheDir(), "abc.bin")
	write := func() {
		t.Helper()
		if err := os.MkdirAll(s.cacheDir(), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(render, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	exists := func() bool { _, err := os.Stat(render); return err == nil }

	// Unstamped cache (an older build filled it): cleared and stamped.
	write()
	if cleared, err := s.EnsureRenderVersion(); err != nil || !cleared || exists() {
		t.Fatalf("unstamped: cleared=%v err=%v exists=%v", cleared, err, exists())
	}
	// Same version: renders kept.
	write()
	if cleared, err := s.EnsureRenderVersion(); err != nil || cleared || !exists() {
		t.Fatalf("current: cleared=%v err=%v exists=%v", cleared, err, exists())
	}
	// Another version's stamp: cleared, restamped.
	os.WriteFile(filepath.Join(s.cacheDir(), renderVersionFile), []byte(strconv.Itoa(renderVersion-1)), 0o644)
	if cleared, err := s.EnsureRenderVersion(); err != nil || !cleared || exists() {
		t.Fatalf("stale: cleared=%v err=%v exists=%v", cleared, err, exists())
	}
	b, _ := os.ReadFile(filepath.Join(s.cacheDir(), renderVersionFile))
	if string(b) != strconv.Itoa(renderVersion)+"\n" {
		t.Fatalf("stamp %q", b)
	}
	// LRU eviction must not drop the stamp (that would clear the cache on the
	// next start).
	s.CacheMax = 1
	s.evictCache()
	if _, err := os.Stat(filepath.Join(s.cacheDir(), renderVersionFile)); err != nil {
		t.Fatalf("stamp evicted: %v", err)
	}
	// No cache dir yet (fresh install): fine.
	if _, err := NewImageStore(t.TempDir()).EnsureRenderVersion(); err != nil {
		t.Fatal(err)
	}
}
