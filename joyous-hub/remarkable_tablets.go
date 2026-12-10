package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// reMarkable tablets for remarkable-bridge: the list the user keeps on the
// bridge's page, and the SSH copy that puts a rendered PNG on a tablet's
// power-off screen. No build tag, so the hub's tests cover it.

// remarkableDefaultHost is the tablet's usual LAN name: it sends DHCP
// hostname "remarkable".
const remarkableDefaultHost = "remarkable.lan"

// Each tablet is two send targets: its own ID shows the photo on the power-off
// screen (the stock /usr/share/remarkable/poweroff.png), and ID+"-sleep" on
// the sleep screen (suspended.png; the tablet's "sleep screen" illustrations
// setting must be off, or its carousel art is drawn over it). rm-print
// bind-mounts any file in its screens folder over the stock image of that name.
const (
	remarkablePowerOffScreen = "poweroff.png"
	remarkableSleepScreen    = "suspended.png"
	remarkableSleepSuffix    = "-sleep"
)

// remarkableSleepID is the sleep-screen target of tablet id.
func remarkableSleepID(tabletID string) string { return tabletID + remarkableSleepSuffix }

// remarkableTarget splits a send target into its tablet and the screen image
// it replaces.
func remarkableTarget(deviceID string) (tabletID, screen string) {
	if strings.HasPrefix(deviceID, "remarkable-") && strings.HasSuffix(deviceID, remarkableSleepSuffix) {
		return strings.TrimSuffix(deviceID, remarkableSleepSuffix), remarkableSleepScreen
	}
	return deviceID, remarkablePowerOffScreen
}

// RemarkableTablet is one tablet added on the bridge's page.
type RemarkableTablet struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Host string `json:"host"`
}

// validRemarkableHost accepts a host name or IP address only: it goes on the
// ssh/scp command line, so nothing that could read as an option or carry a
// user, port or path.
func validRemarkableHost(h string) error {
	if h == "" {
		return errors.New("host is required")
	}
	if len(h) > 253 {
		return errors.New("host is too long")
	}
	if h[0] == '-' || h[0] == '.' {
		return fmt.Errorf("host %q must start with a letter or digit", h)
	}
	for _, c := range h {
		ok := c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '.' || c == '-' || c == ':'
		if !ok {
			return fmt.Errorf("host %q may only hold letters, digits, '.', '-' and ':'", h)
		}
	}
	return nil
}

// RemarkableTabletStore keeps the tablets in {data_dir}/tablets.json.
type RemarkableTabletStore struct {
	mu      sync.Mutex
	path    string
	tablets []RemarkableTablet
}

func NewRemarkableTabletStore(dataDir string) *RemarkableTabletStore {
	return &RemarkableTabletStore{path: filepath.Join(dataDir, "tablets.json")}
}

// Load reads the list; a missing file is an empty list.
func (s *RemarkableTabletStore) Load() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, err := os.ReadFile(s.path)
	if errors.Is(err, os.ErrNotExist) {
		s.tablets = nil
		return nil
	}
	if err != nil {
		return err
	}
	var t []RemarkableTablet
	if err := json.Unmarshal(b, &t); err != nil {
		return fmt.Errorf("parse %s: %w", s.path, err)
	}
	s.tablets = t
	return nil
}

func (s *RemarkableTabletStore) saveLocked() error {
	if err := os.MkdirAll(filepath.Dir(s.path), 0o755); err != nil {
		return err
	}
	b, err := json.MarshalIndent(s.tablets, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, s.path)
}

// List returns the tablets sorted by name.
func (s *RemarkableTabletStore) List() []RemarkableTablet {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := append([]RemarkableTablet(nil), s.tablets...)
	sort.SliceStable(out, func(i, j int) bool { return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name) })
	return out
}

// Get returns the tablet with id.
func (s *RemarkableTabletStore) Get(id string) (RemarkableTablet, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, t := range s.tablets {
		if t.ID == id {
			return t, true
		}
	}
	return RemarkableTablet{}, false
}

// Add stores a new tablet. An empty host means remarkableDefaultHost and an
// empty name the host.
func (s *RemarkableTabletStore) Add(name, host string) (RemarkableTablet, error) {
	host = strings.TrimSpace(host)
	if host == "" {
		host = remarkableDefaultHost
	}
	if err := validRemarkableHost(host); err != nil {
		return RemarkableTablet{}, err
	}
	name = strings.TrimSpace(name)
	if name == "" {
		name = host
	}
	var b [4]byte
	if _, err := rand.Read(b[:]); err != nil {
		return RemarkableTablet{}, err
	}
	t := RemarkableTablet{ID: "remarkable-" + hex.EncodeToString(b[:]), Name: name, Host: host}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, o := range s.tablets {
		if strings.EqualFold(o.Host, host) {
			return RemarkableTablet{}, fmt.Errorf("%s is already added (%s)", host, o.Name)
		}
	}
	s.tablets = append(s.tablets, t)
	if err := s.saveLocked(); err != nil {
		s.tablets = s.tablets[:len(s.tablets)-1]
		return RemarkableTablet{}, err
	}
	return t, nil
}

// Remove deletes the tablet with id; false if there was none.
func (s *RemarkableTabletStore) Remove(id string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, t := range s.tablets {
		if t.ID == id {
			prev := s.tablets
			s.tablets = append(append([]RemarkableTablet(nil), prev[:i]...), prev[i+1:]...)
			if err := s.saveLocked(); err != nil {
				s.tablets = prev
				return false, err
			}
			return true, nil
		}
	}
	return false, nil
}

// remarkableSSH runs ssh and scp against tablets. It never handles a
// password: BatchMode makes a missing key fail at once rather than prompt.
type remarkableSSH struct {
	User       string // default root
	ScreensDir string // default /home/root/.rm-print/screens
	// run executes a command; nil runs it for real. Tests replace it.
	run func(ctx context.Context, name string, args ...string) ([]byte, error)

	mu sync.Mutex
	// Identity is the key file passed as ssh -i; empty uses ssh's own keys and
	// agent. Chosen on the bridge's page, so it changes while the bridge runs:
	// read it with identity(), change it with SetIdentity.
	Identity string
}

func newRemarkableSSH(cfg RemarkableBridgeConfig) *remarkableSSH {
	return &remarkableSSH{User: cfg.SSHUser, Identity: cfg.SSHIdentity, ScreensDir: cfg.ScreensDir}
}

func (r *remarkableSSH) identity() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.Identity
}

// SetIdentity switches the key the next ssh/scp uses.
func (r *remarkableSSH) SetIdentity(path string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.Identity = path
}

func (r *remarkableSSH) user() string {
	if r.User == "" {
		return "root"
	}
	return r.User
}

func (r *remarkableSSH) screensDir() string {
	if r.ScreensDir == "" {
		return "/home/root/.rm-print/screens"
	}
	return r.ScreensDir
}

// options are the -o flags shared by ssh and scp. A tablet not yet in
// known_hosts is trusted on first contact (accept-new); a changed key is
// still refused.
func (r *remarkableSSH) options() []string {
	opts := []string{
		"-o", "BatchMode=yes",
		"-o", "ConnectTimeout=10",
		"-o", "StrictHostKeyChecking=accept-new",
	}
	if id := r.identity(); id != "" {
		// Only this key: an agent's keys (say, forwarded into a login
		// session) would otherwise make a test from a shell pass where the
		// bridge, running without that agent, fails.
		opts = append(opts, "-i", id, "-o", "IdentitiesOnly=yes")
	}
	return opts
}

func (r *remarkableSSH) exec(ctx context.Context, name string, args ...string) error {
	run := r.run
	if run == nil {
		run = func(ctx context.Context, name string, args ...string) ([]byte, error) {
			return exec.CommandContext(ctx, name, args...).CombinedOutput()
		}
	}
	out, err := run(ctx, name, args...)
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if msg != "" {
			return fmt.Errorf("%s: %w: %s", name, err, msg)
		}
		return fmt.Errorf("%s: %w", name, err)
	}
	return nil
}

// shellQuote single-quotes s for the remote shell.
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// remarkableCommands are the two commands that replace host's screen image
// (remarkablePowerOffScreen or remarkableSleepScreen) with the PNG at local:
// scp it to a .part name (rm-print ignores files not ending .png), then rename
// it into place in one step, so the tablet never sees a half-copied image.
func (r *remarkableSSH) commands(host, local, screen string) (scp, ssh []string) {
	dir := r.screensDir()
	final := path.Join(dir, screen)
	part := final + ".part"
	target := r.user() + "@" + host
	scp = append(append([]string{"-q"}, r.options()...), "--", local, target+":"+part)
	ssh = append(r.options(), "--", target, "mv -f "+shellQuote(part)+" "+shellQuote(final))
	return scp, ssh
}

// Deliver copies png onto host's screen image (remarkablePowerOffScreen or
// remarkableSleepScreen).
func (r *remarkableSSH) Deliver(ctx context.Context, host, screen string, png []byte) error {
	if err := validRemarkableHost(host); err != nil {
		return err
	}
	if screen != remarkablePowerOffScreen && screen != remarkableSleepScreen {
		return fmt.Errorf("unknown screen %q", screen)
	}
	f, err := os.CreateTemp("", "joyous-remarkable-*.png")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err := f.Write(png); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	scp, ssh := r.commands(host, f.Name(), screen)
	if err := r.exec(ctx, "scp", scp...); err != nil {
		return err
	}
	return r.exec(ctx, "ssh", ssh...)
}

// Check runs a no-op over SSH: it proves the key is accepted and rm-print's
// screens directory exists.
func (r *remarkableSSH) Check(ctx context.Context, host string) error {
	if err := validRemarkableHost(host); err != nil {
		return err
	}
	args := append(r.options(), "--", r.user()+"@"+host, "test -d "+shellQuote(r.screensDir()))
	if err := r.exec(ctx, "ssh", args...); err != nil {
		return fmt.Errorf("%w (is rm-print installed, and the chosen SSH key in the tablet's authorized_keys? The tablet's dropbear may refuse RSA keys: use ed25519)", err)
	}
	return nil
}

// remarkableReachable reports whether host answers on the SSH port. A tablet
// that's asleep or powered off has its Wi-Fi off and doesn't.
func remarkableReachable(ctx context.Context, host string) bool {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	var d net.Dialer
	c, err := d.DialContext(ctx, "tcp", net.JoinHostPort(host, "22"))
	if err != nil {
		return false
	}
	c.Close()
	return true
}

// remarkableSettings are the bridge settings chosen on its page, kept in
// {data_dir}/settings.json. They override remarkable-config.yaml.
type remarkableSettings struct {
	// SSHIdentity is the private key file for ssh -i; nil means not chosen on
	// the page (the config file's ssh_identity applies), "" ssh's own keys.
	SSHIdentity *string `json:"ssh_identity,omitempty"`
}

func remarkableSettingsPath(dataDir string) string {
	return filepath.Join(dataDir, "settings.json")
}

func loadRemarkableSettings(dataDir string) (remarkableSettings, error) {
	var st remarkableSettings
	b, err := os.ReadFile(remarkableSettingsPath(dataDir))
	if errors.Is(err, os.ErrNotExist) {
		return st, nil
	}
	if err != nil {
		return st, err
	}
	if err := json.Unmarshal(b, &st); err != nil {
		return st, fmt.Errorf("parse %s: %w", remarkableSettingsPath(dataDir), err)
	}
	return st, nil
}

func saveRemarkableSettings(dataDir string, st remarkableSettings) error {
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		return err
	}
	b, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	p := remarkableSettingsPath(dataDir)
	if err := os.WriteFile(p+".tmp", b, 0o644); err != nil {
		return err
	}
	return os.Rename(p+".tmp", p)
}

// remarkableSSHKey is a private key the page offers: one in ~/.ssh with a
// matching .pub, whose first field names its type.
type remarkableSSHKey struct {
	Path    string `json:"path"`
	Name    string `json:"name"`
	Type    string `json:"type"` // e.g. ssh-ed25519, ssh-rsa
	Comment string `json:"comment,omitempty"`
}

// remarkableSSHKeys lists the key pairs in dir (normally ~/.ssh), by name.
func remarkableSSHKeys(dir string) []remarkableSSHKey {
	pubs, _ := filepath.Glob(filepath.Join(dir, "*.pub"))
	var keys []remarkableSSHKey
	for _, pub := range pubs {
		priv := strings.TrimSuffix(pub, ".pub")
		if fi, err := os.Stat(priv); err != nil || !fi.Mode().IsRegular() {
			continue
		}
		b, err := os.ReadFile(pub)
		if err != nil {
			continue
		}
		f := strings.Fields(string(b))
		if len(f) < 2 || !strings.HasPrefix(f[0], "ssh-") && !strings.HasPrefix(f[0], "ecdsa-") && !strings.HasPrefix(f[0], "sk-") {
			continue
		}
		k := remarkableSSHKey{Path: priv, Name: filepath.Base(priv), Type: f[0]}
		if len(f) > 2 {
			k.Comment = strings.Join(f[2:], " ")
		}
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool { return keys[i].Name < keys[j].Name })
	return keys
}

// validRemarkableIdentity accepts "" (ssh's own keys) or an absolute path to
// a regular file: it goes on the ssh command line after -i.
func validRemarkableIdentity(p string) error {
	if p == "" {
		return nil
	}
	if !filepath.IsAbs(p) {
		return fmt.Errorf("key %q must be an absolute path", p)
	}
	fi, err := os.Stat(p)
	if err != nil {
		return fmt.Errorf("key %s: %w", p, err)
	}
	if !fi.Mode().IsRegular() {
		return fmt.Errorf("key %s is not a file", p)
	}
	return nil
}
