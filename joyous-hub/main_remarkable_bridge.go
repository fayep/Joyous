//go:build remarkablebridge

package main

import (
	"context"
	"encoding/json"
	"log"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"joyous-hub/bridgehub"
	"joyous-hub/internal/linkmeta"
	"joyous-hub/protocol"
)

// remarkable-bridge puts album photos on reMarkable Paper Pro tablets' power-
// off screens. The hub sends send.image; the bridge renders the PNG
// (remarkable.go) and copies it to the tablet over SSH, where rm-print shows
// it in place of the stock image. Tablets are added on the bridge's page.

// remarkableProbeInterval is how often the bridge checks which tablets answer
// on SSH, for the Devices tab's online badge.
const remarkableProbeInterval = time.Minute

// remarkableSendTimeout bounds one send: fetch, render (a few seconds) and copy.
const remarkableSendTimeout = 3 * time.Minute

func main() {
	cfgPath := configPathFromArgs(os.Args)
	if cfgPath == "" {
		var err error
		cfgPath, err = DefaultRemarkableConfigPath()
		if err != nil {
			log.Fatalf("config path: %v", err)
		}
	}
	cfg, err := LoadRemarkableBridgeConfig(cfgPath)
	if err != nil {
		log.Fatalf("config: %v", err)
	}
	startBridgeLogging(cfg.LogDir)
	if _, err := os.Stat(cfgPath); err == nil {
		log.Printf("config: %s", cfgPath)
	}
	log.Printf("remarkable-bridge version %s", linkmeta.Version)

	bridgeID := cfg.BridgeID
	if bridgeID == "" {
		bridgeID = protocol.KindRemarkable
	}
	tablets := NewRemarkableTabletStore(cfg.DataDir)
	if err := tablets.Load(); err != nil {
		log.Fatalf("tablets: %v", err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	state := &remarkableBridgeState{
		tablets: tablets,
		ssh:     newRemarkableSSH(cfg),
		online:  map[string]bool{},
		seen:    map[string]time.Time{},
		dataDir: cfg.DataDir,
	}
	// A key chosen on the bridge's page outranks the config file's.
	if st, err := loadRemarkableSettings(cfg.DataDir); err != nil {
		log.Printf("remarkable-bridge: settings: %v (using the config file's)", err)
	} else if st.SSHIdentity != nil {
		state.ssh.SetIdentity(*st.SSHIdentity)
	}
	if id := state.ssh.identity(); id != "" {
		log.Printf("remarkable-bridge: SSH key %s", id)
	} else {
		log.Printf("remarkable-bridge: SSH key: ssh's defaults")
	}
	ui := newRemarkableBridgeUI(state)

	client, err := bridgehub.Connect(bridgehub.ClientConfig{
		HubMQTT:  cfg.HubMQTT,
		BridgeID: bridgeID,
		Kind:     protocol.KindRemarkable,
		Hello: protocol.HelloPayload{
			Kind:         protocol.KindRemarkable,
			Capabilities: []string{protocol.CapConfigUI},
		},
		OnCommand: func(cmd protocol.CmdPayload) {
			// Off the MQTT thread: a send renders and copies for seconds.
			go handleRemarkableBridgeCommand(ctx, state, cmd)
		},
		// Republish on every (re)connect: a hub restart drops retained device state.
		OnReconnect: func(c *bridgehub.Client) {
			state.setClient(c)
			go state.probeAndPublish(ctx)
		},
		UIHTTP: ui,
	})
	if err != nil {
		log.Fatalf("hub connect: %v", err)
	}
	state.setClient(client)
	defer client.Disconnect()

	go func() {
		tick := time.NewTicker(remarkableProbeInterval)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				state.probeAndPublish(ctx)
			}
		}
	}()

	<-ctx.Done()
	log.Println("remarkable-bridge shutting down...")
}

type remarkableBridgeState struct {
	tablets *RemarkableTabletStore
	ssh     *remarkableSSH
	dataDir string // settings.json lives here

	settingsMu sync.Mutex // serialises settings.json writes

	mu     sync.Mutex
	client *bridgehub.Client
	online map[string]bool      // tablet ID → answered on SSH at the last probe
	seen   map[string]time.Time // tablet ID → last time it answered
	sendMu sync.Mutex           // one send at a time: they share the tablets' single file
}

// setClient records the hub connection; OnReconnect can fire before
// bridgehub.Connect returns it.
func (s *remarkableBridgeState) setClient(c *bridgehub.Client) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.client = c
}

func (s *remarkableBridgeState) hub() *bridgehub.Client {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.client
}

func (s *remarkableBridgeState) markSeen(id string, ok bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.online[id] = ok
	if ok {
		s.seen[id] = time.Now().UTC()
	}
}

// probeAndPublish checks each tablet's SSH port, then republishes the list.
func (s *remarkableBridgeState) probeAndPublish(ctx context.Context) {
	for _, t := range s.tablets.List() {
		s.markSeen(t.ID, remarkableReachable(ctx, t.Host))
	}
	s.publish()
}

// publish sends the hub the tablet list as devices.sync; a tablet removed on
// the page drops out of Devices because it's missing from the snapshot.
func (s *remarkableBridgeState) publish() {
	client := s.hub()
	if client == nil {
		return
	}
	list := s.tablets.List()
	s.mu.Lock()
	devs := make([]protocol.BridgeDevice, 0, 2*len(list))
	for _, t := range list {
		// Two targets per tablet (see remarkableTarget): the tablet's own ID
		// is the power-off screen, so its colour override and history carry
		// over; the sleep screen shares that override (DeviceRegistry).
		for _, target := range []struct{ id, label string }{
			{t.ID, "power off"},
			{remarkableSleepID(t.ID), "sleep"},
		} {
			devs = append(devs, protocol.BridgeDevice{
				ID:                target.id,
				Type:              protocol.KindRemarkable,
				Name:              t.Name + " (" + target.label + ")",
				IP:                t.Host,
				Connected:         s.online[t.ID],
				LastSeen:          s.seen[t.ID],
				Portrait:          true,
				DisplayCropFormat: remarkableCropPortrait,
				DisplayWidth:      remarkableW,
				DisplayHeight:     remarkableH,
			})
		}
	}
	s.mu.Unlock()
	if err := client.PublishDevices(devs); err != nil {
		log.Printf("remarkable-bridge: publish devices: %v", err)
	}
}

func handleRemarkableBridgeCommand(ctx context.Context, s *remarkableBridgeState, cmd protocol.CmdPayload) {
	switch cmd.Cmd {
	case protocol.CmdDiscover:
		s.probeAndPublish(ctx)
	case protocol.CmdSendImage:
		var body protocol.SendImageBody
		if err := json.Unmarshal(cmd.Body, &body); err != nil {
			log.Printf("remarkable-bridge send.image: bad body: %v", err)
			return
		}
		err := deliverRemarkableImage(ctx, s, body, cmd.DeviceID)
		if err != nil {
			log.Printf("remarkable-bridge send.image device=%s image=%s: %v", cmd.DeviceID, body.ImageID, err)
		} else {
			log.Printf("remarkable-bridge send.image device=%s image=%s: delivered", cmd.DeviceID, body.ImageID)
		}
		if client := s.hub(); client != nil && body.SendID != "" {
			complete := protocol.SendCompletePayload{SendID: body.SendID, DeviceID: cmd.DeviceID, Success: err == nil}
			if err != nil {
				complete.Detail = err.Error()
			}
			if pubErr := client.PublishSendComplete(complete); pubErr != nil {
				log.Printf("remarkable-bridge send.complete: %v", pubErr)
			}
		}
	default:
		log.Printf("remarkable-bridge: unhandled cmd %q", cmd.Cmd)
	}
}

func deliverRemarkableImage(ctx context.Context, s *remarkableBridgeState, body protocol.SendImageBody, deviceID string) error {
	tabletID, screen := remarkableTarget(deviceID)
	t, ok := s.tablets.Get(tabletID)
	if !ok {
		return errUnknownTablet(deviceID)
	}
	ctx, cancel := context.WithTimeout(ctx, remarkableSendTimeout)
	defer cancel()
	png, err := bridgeEncodeRemarkable(ctx, body)
	if err != nil {
		return err
	}
	if client := s.hub(); client != nil && body.SendID != "" {
		_ = client.PublishSendComplete(protocol.SendCompletePayload{
			SendID: body.SendID, DeviceID: deviceID, Phase: "downloading",
		})
	}
	s.sendMu.Lock()
	defer s.sendMu.Unlock()
	err = s.ssh.Deliver(ctx, t.Host, screen, png)
	s.markSeen(t.ID, err == nil || remarkableReachable(ctx, t.Host))
	s.publish()
	return err
}

type errUnknownTablet string

func (e errUnknownTablet) Error() string { return "unknown tablet " + string(e) }
