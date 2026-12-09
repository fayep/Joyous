//go:build remarkablebridge

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"time"

	"joyous-hub/bridgehub"
)

// remarkableBridgeUI serves the bridge's page (add, check and remove tablets),
// tunneled to the hub over MQTT at /remarkable/ like the other bridges' pages.
type remarkableBridgeUI struct {
	state *remarkableBridgeState
	mux   *http.ServeMux
}

func newRemarkableBridgeUI(state *remarkableBridgeState) *remarkableBridgeUI {
	ui := &remarkableBridgeUI{state: state, mux: http.NewServeMux()}
	ui.mux.HandleFunc("GET /remarkable/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write([]byte(remarkableBridgePageHTML))
	})
	ui.mux.HandleFunc("GET /remarkable", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/remarkable/", http.StatusFound)
	})
	ui.mux.HandleFunc("GET /remarkable/api/tablets", ui.handleList)
	ui.mux.HandleFunc("POST /remarkable/api/tablets", ui.handleAdd)
	ui.mux.HandleFunc("DELETE /remarkable/api/tablets/{id}", ui.handleRemove)
	ui.mux.HandleFunc("POST /remarkable/api/tablets/{id}/check", ui.handleCheck)
	ui.mux.HandleFunc("GET /remarkable/api/settings", ui.handleSettingsGet)
	ui.mux.HandleFunc("PUT /remarkable/api/settings", ui.handleSettingsPut)
	return ui
}

type remarkableTabletJSON struct {
	RemarkableTablet
	Online bool `json:"online"`
}

func (ui *remarkableBridgeUI) handleList(w http.ResponseWriter, r *http.Request) {
	list := ui.state.tablets.List()
	ui.state.mu.Lock()
	out := make([]remarkableTabletJSON, 0, len(list))
	for _, t := range list {
		out = append(out, remarkableTabletJSON{t, ui.state.online[t.ID]})
	}
	ui.state.mu.Unlock()
	writeRemarkableJSON(w, map[string]any{"tablets": out, "default_host": remarkableDefaultHost})
}

func (ui *remarkableBridgeUI) handleAdd(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name string `json:"name"`
		Host string `json:"host"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	t, err := ui.state.tablets.Add(body.Name, body.Host)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ui.state.markSeen(t.ID, remarkableReachable(ctx, t.Host))
	ui.state.publish()
	writeRemarkableJSON(w, t)
}

func (ui *remarkableBridgeUI) handleRemove(w http.ResponseWriter, r *http.Request) {
	ok, err := ui.state.tablets.Remove(r.PathValue("id"))
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if !ok {
		http.Error(w, "no such tablet", http.StatusNotFound)
		return
	}
	ui.state.publish()
	writeRemarkableJSON(w, map[string]any{"ok": true})
}

// handleCheck tries the SSH login the sends use, so setup problems (no key,
// rm-print missing) show on the page rather than at the first send.
func (ui *remarkableBridgeUI) handleCheck(w http.ResponseWriter, r *http.Request) {
	t, ok := ui.state.tablets.Get(r.PathValue("id"))
	if !ok {
		http.Error(w, "no such tablet", http.StatusNotFound)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	err := ui.state.ssh.Check(ctx, t.Host)
	ui.state.markSeen(t.ID, err == nil || remarkableReachable(ctx, t.Host))
	ui.state.publish()
	if err != nil {
		writeRemarkableJSON(w, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeRemarkableJSON(w, map[string]any{"ok": true})
}

// handleSettingsGet returns the SSH key in use and the key pairs in ~/.ssh
// the page offers.
func (ui *remarkableBridgeUI) handleSettingsGet(w http.ResponseWriter, r *http.Request) {
	var keys []remarkableSSHKey
	if home, err := os.UserHomeDir(); err == nil {
		keys = remarkableSSHKeys(filepath.Join(home, ".ssh"))
	}
	if keys == nil {
		keys = []remarkableSSHKey{}
	}
	writeRemarkableJSON(w, map[string]any{
		"ssh_identity": ui.state.ssh.identity(),
		"ssh_user":     ui.state.ssh.user(),
		"keys":         keys,
	})
}

// handleSettingsPut chooses the SSH key; the next check or send uses it, no
// restart needed.
func (ui *remarkableBridgeUI) handleSettingsPut(w http.ResponseWriter, r *http.Request) {
	var body struct {
		SSHIdentity *string `json:"ssh_identity"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.SSHIdentity == nil {
		http.Error(w, "ssh_identity required", http.StatusBadRequest)
		return
	}
	id := strings.TrimSpace(*body.SSHIdentity)
	if err := validRemarkableIdentity(id); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	ui.state.settingsMu.Lock()
	defer ui.state.settingsMu.Unlock()
	st, err := loadRemarkableSettings(ui.state.dataDir)
	if err != nil {
		log.Printf("remarkable-bridge: settings: %v (replacing)", err)
		st = remarkableSettings{}
	}
	st.SSHIdentity = &id
	if err := saveRemarkableSettings(ui.state.dataDir, st); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	ui.state.ssh.SetIdentity(id)
	if id == "" {
		log.Printf("remarkable-bridge: SSH key: ssh's defaults")
	} else {
		log.Printf("remarkable-bridge: SSH key %s", id)
	}
	writeRemarkableJSON(w, map[string]any{"ok": true, "ssh_identity": id})
}

func writeRemarkableJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(v)
}

// ServeUIHTTP implements bridgehub.UIHTTPHandler: the hub tunnels
// /remarkable/… requests here over MQTT.
func (ui *remarkableBridgeUI) ServeUIHTTP(method, path string, headers map[string]string, body []byte) (int, string, map[string]string, []byte) {
	req, err := http.NewRequest(method, path, bytes.NewReader(body))
	if err != nil {
		return http.StatusBadRequest, "text/plain", nil, []byte(err.Error())
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rr := httptest.NewRecorder()
	ui.mux.ServeHTTP(rr, req)
	res := rr.Result()
	ct := res.Header.Get("Content-Type")
	if ct == "" {
		ct = "text/plain; charset=utf-8"
	}
	hdr := map[string]string{}
	for k := range res.Header {
		hdr[k] = res.Header.Get(k)
	}
	return res.StatusCode, ct, hdr, rr.Body.Bytes()
}

var _ bridgehub.UIHTTPHandler = (*remarkableBridgeUI)(nil)
