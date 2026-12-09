package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	weatherCacheFile  = "weather_cache.json"
	weatherCacheFresh = 30 * time.Minute
	weatherCacheStale = 24 * time.Hour
)

type weatherCacheEntry struct {
	Snapshot  WeatherSnapshot `json:"snapshot"`
	FetchedAt time.Time       `json:"fetched_at"`
}

type cachedWeatherFetcher struct {
	inner    weatherClient
	dir      string
	mu       sync.Mutex
	failures int // consecutive failed fetches, for the recovery log
	entries  map[string]weatherCacheEntry
}

func newCachedWeatherFetcher(inner weatherClient, dataDir string) *cachedWeatherFetcher {
	c := &cachedWeatherFetcher{
		inner:   inner,
		dir:     dataDir,
		entries: make(map[string]weatherCacheEntry),
	}
	c.load()
	return c
}

func weatherCacheKey(cfg OverlayConfig) string {
	return fmt.Sprintf("%s|%.4f|%.4f|%s",
		strings.TrimSpace(cfg.Location),
		cfg.Latitude,
		cfg.Longitude,
		strings.TrimSpace(cfg.Timezone),
	)
}

func (c *cachedWeatherFetcher) Fetch(ctx context.Context, cfg OverlayConfig) (WeatherSnapshot, error) {
	snap, err := c.fetch(ctx, cfg)
	if err != nil {
		return snap, err
	}
	// The overlay's date is today's, whatever the age of the weather: a cached
	// or stale reading must not put yesterday's date on a photo.
	snap.DisplayDate = overlayToday(cfg, time.Now())
	return snap, nil
}

func (c *cachedWeatherFetcher) fetch(ctx context.Context, cfg OverlayConfig) (WeatherSnapshot, error) {
	key := weatherCacheKey(cfg)
	now := time.Now()

	c.mu.Lock()
	if ent, ok := c.entries[key]; ok && now.Sub(ent.FetchedAt) < weatherCacheFresh {
		snap := ent.Snapshot
		c.mu.Unlock()
		return snap, nil
	}
	c.mu.Unlock()

	snap, err := c.inner.Fetch(ctx, cfg)
	if err != nil && ctx.Err() == nil {
		// open-meteo now and then stalls a TLS handshake; a fresh connection
		// usually goes straight through.
		log.Printf("weather: open-meteo fetch failed (%v); retrying once", err)
		snap, err = c.inner.Fetch(ctx, cfg)
	}
	if err == nil {
		c.mu.Lock()
		failed := c.failures
		c.failures = 0
		c.mu.Unlock()
		if failed > 0 {
			log.Printf("weather: open-meteo reachable again after %d failed fetch(es)", failed)
		}
		c.store(key, snap)
		return snap, nil
	}

	c.mu.Lock()
	c.failures++
	ent, ok := c.entries[key]
	c.mu.Unlock()
	if ok && now.Sub(ent.FetchedAt) < weatherCacheStale {
		log.Printf("weather: open-meteo unavailable (%v); using cached data from %s ago",
			err, now.Sub(ent.FetchedAt).Round(time.Second))
		return ent.Snapshot, nil
	}
	return WeatherSnapshot{}, err
}

// overlayToday is now in the overlay's time zone, or the hub's when it has none
// (or an unknown one).
func overlayToday(cfg OverlayConfig, now time.Time) time.Time {
	if tz := strings.TrimSpace(cfg.Timezone); tz != "" {
		if loc, err := time.LoadLocation(tz); err == nil {
			return now.In(loc)
		}
	}
	return now.Local()
}

func (c *cachedWeatherFetcher) store(key string, snap WeatherSnapshot) {
	ent := weatherCacheEntry{Snapshot: snap, FetchedAt: time.Now()}
	c.mu.Lock()
	c.entries[key] = ent
	c.mu.Unlock()
	c.persist()
}

func (c *cachedWeatherFetcher) cachePath() string {
	return filepath.Join(c.dir, weatherCacheFile)
}

func (c *cachedWeatherFetcher) load() {
	if c.dir == "" {
		return
	}
	data, err := os.ReadFile(c.cachePath())
	if err != nil {
		return
	}
	var entries map[string]weatherCacheEntry
	if err := json.Unmarshal(data, &entries); err != nil {
		log.Printf("weather: ignore corrupt cache: %v", err)
		return
	}
	now := time.Now()
	c.mu.Lock()
	defer c.mu.Unlock()
	for key, ent := range entries {
		if now.Sub(ent.FetchedAt) <= weatherCacheStale {
			c.entries[key] = ent
		}
	}
}

func (c *cachedWeatherFetcher) persist() {
	if c.dir == "" {
		return
	}
	c.mu.Lock()
	entries := make(map[string]weatherCacheEntry, len(c.entries))
	now := time.Now()
	for key, ent := range c.entries {
		if now.Sub(ent.FetchedAt) <= weatherCacheStale {
			entries[key] = ent
		}
	}
	c.mu.Unlock()
	if err := os.MkdirAll(c.dir, 0755); err != nil {
		log.Printf("weather: cache mkdir: %v", err)
		return
	}
	b, err := json.MarshalIndent(entries, "", "  ")
	if err != nil {
		return
	}
	if err := os.WriteFile(c.cachePath(), b, 0644); err != nil {
		log.Printf("weather: cache write: %v", err)
	}
}

func newWeatherClient(dataDir string) weatherClient {
	inner := &weatherFetcher{client: &http.Client{Timeout: 9 * time.Second}}
	return newCachedWeatherFetcher(inner, dataDir)
}
