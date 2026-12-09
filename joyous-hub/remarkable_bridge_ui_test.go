//go:build remarkablebridge

package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Choosing a key on the page takes effect at once and is saved for the
// next start.
func TestRemarkableUISettingsPut(t *testing.T) {
	dataDir := t.TempDir()
	key := filepath.Join(t.TempDir(), "joyous_ed25519")
	if err := os.WriteFile(key, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	state := &remarkableBridgeState{
		tablets: NewRemarkableTabletStore(dataDir),
		ssh:     &remarkableSSH{Identity: "/from/config"},
		online:  map[string]bool{},
		seen:    map[string]time.Time{},
		dataDir: dataDir,
	}
	ui := newRemarkableBridgeUI(state)

	code, _, _, body := ui.ServeUIHTTP("PUT", "/remarkable/api/settings", map[string]string{"Content-Type": "application/json"},
		[]byte(`{"ssh_identity":"`+key+`"}`))
	if code != 200 {
		t.Fatalf("PUT: %d %s", code, body)
	}
	if got := state.ssh.identity(); got != key {
		t.Fatalf("live identity %q, want %q", got, key)
	}
	st, err := loadRemarkableSettings(dataDir)
	if err != nil || st.SSHIdentity == nil || *st.SSHIdentity != key {
		t.Fatalf("saved %+v %v", st, err)
	}

	code, _, _, body = ui.ServeUIHTTP("GET", "/remarkable/api/settings", nil, nil)
	var got struct {
		SSHIdentity string `json:"ssh_identity"`
	}
	if code != 200 || json.Unmarshal(body, &got) != nil || got.SSHIdentity != key {
		t.Fatalf("GET: %d %s", code, body)
	}

	code, _, _, body = ui.ServeUIHTTP("PUT", "/remarkable/api/settings", nil, []byte(`{"ssh_identity":"-oProxyCommand=evil"}`))
	if code != 400 || !strings.Contains(string(body), "absolute") {
		t.Fatalf("bad key accepted: %d %s", code, body)
	}
	if state.ssh.identity() != key {
		t.Fatal("rejected key replaced the live one")
	}
}
