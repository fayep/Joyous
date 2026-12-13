//go:build samsungbridge

package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"joyous-hub/bridgehub"
	"joyous-hub/internal/linkmeta"
	"joyous-hub/protocol"
)

func main() {
	cfgPath := configPathFromArgs(os.Args)
	if cfgPath == "" {
		var err error
		cfgPath, err = DefaultSamsungConfigPath()
		if err != nil {
			log.Fatalf("config path: %v", err)
		}
	}
	fileCfg, err := LoadSamsungBridgeConfig(cfgPath)
	if err != nil {
		log.Fatalf("config: %v", err)
	}
	if _, err := os.Stat(cfgPath); err == nil {
		log.Printf("config: %s", cfgPath)
	}

	hubMQTT := flag.String("hub-mqtt", fileCfg.HubMQTT, "hub joyous MQTT broker")
	bridgeID := flag.String("bridge-id", fileCfg.BridgeID, "bridge id announced to hub")
	hubHTTP := flag.String("hub-http", fileCfg.HubHTTP, "Joyous hub HTTP base URL")
	dataDir := flag.String("data-dir", fileCfg.DataDir, "bridge data directory")
	hubDataDir := flag.String("hub-data-dir", fileCfg.HubDataDir, "hub data directory (frame PNG cache)")
	serverAddr := flag.String("server-addr", fileCfg.ServerAddr, "public HTTP address for Samsung content URLs (hub :18080)")
	discoverSubnetsFlag := flag.String("discover-subnets", fileCfg.DiscoverSubnets, "comma-separated LAN prefixes for MDC fallback sweep")
	logDir := flag.String("log-dir", fileCfg.LogDir, "append logs to stdout.log and stderr.log in this directory")
	flag.String("config", cfgPath, "config file")
	flag.Parse()
	startBridgeLogging(*logDir)

	if *bridgeID == "" {
		*bridgeID = protocol.KindSamsung
	}
	*hubDataDir = reconcileHubDataDir(*hubDataDir)
	if err := os.MkdirAll(*dataDir, 0755); err != nil {
		log.Fatalf("data-dir: %v", err)
	}
	discoverSubnets = parseDiscoverSubnets(*discoverSubnetsFlag)

	log.Printf("samsung-bridge version %s", linkmeta.Version)

	registryDir := bridgeRegistryDir(*dataDir, *hubDataDir, "samsung")
	if err := os.MkdirAll(registryDir, 0755); err != nil {
		log.Fatalf("device registry dir: %v", err)
	}
	devices := NewDeviceRegistry(registryDir)
	if err := devices.Load(); err != nil {
		log.Printf("warn: load devices: %v", err)
	}
	if n, err := devices.ImportSamsungFrom(*hubDataDir); err != nil {
		log.Printf("warn: import hub Samsung devices: %v", err)
	} else if n > 0 {
		log.Printf("imported %d Samsung device(s) from hub data dir %s", n, *hubDataDir)
		if err := devices.Save(); err != nil {
			log.Printf("warn: save imported devices: %v", err)
		}
	}

	pngRoot := strings.TrimSpace(*hubDataDir)
	if pngRoot == "" {
		log.Printf("warn: hub_data_dir unset; Samsung PNGs stay in bridge data_dir (frames may not fetch them)")
		pngRoot = *dataDir
	}
	log.Printf("samsung PNG cache root %s (hub serves GET /samsung/{frameId}/…)", filepath.Join(pngRoot, "samsung"))

	samsungStore := NewSamsungStore(pngRoot)
	samsungBattery := NewSamsungBatteryStore(*dataDir)
	if err := samsungBattery.Load(); err != nil {
		log.Printf("warn: load samsung battery history: %v", err)
	}

	hubPlayAddr := *serverAddr
	if hubPlayAddr == "" {
		hubPlayAddr = hubHTTPHostPort(*hubHTTP)
	}
	hubPlayIP := resolvedLANIP(hubPlayAddr)

	imageStore, err := NewImageStoreE(*dataDir)
	if err != nil {
		log.Fatalf("image store: %v", err)
	}
	overlayStore := NewOverlayStore(*dataDir)

	hub := &Hub{
		devices:        devices,
		samsungBattery: samsungBattery,
		samsungAliases: loadSamsungFrameAliases(filepath.Join(pngRoot, "samsung")),
		samsung:        samsungStore,
		sendDelivery:   NewSendDeliveryTracker(),
		images:         imageStore,
		overlay:        overlayStore,
		serverAddr:     hubPlayAddr,
		hubIP:          hubPlayIP,
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	uiHandler := &samsungBridgeHTTPHandler{hub: hub}

	var hubClient *bridgehub.Client
	hubClient, err = bridgehub.Connect(bridgehub.ClientConfig{
		HubMQTT:  *hubMQTT,
		BridgeID: *bridgeID,
		Kind:     protocol.KindSamsung,
		Hello: protocol.HelloPayload{
			Kind: protocol.KindSamsung,
			// Frame POSTs progress to the hub host from content.json; hub tunnels here.
			HTTPPaths: []string{"/content-transfer-progress"},
		},
		OnCommand: func(cmd protocol.CmdPayload) {
			handleSamsungBridgeCommand(ctx, hub, hubClient, cmd)
		},
		// Gratuitously republish devices on every (re)connect — including the first — so a hub
		// restart (which drops the in-process broker's retained device state) doesn't leave the
		// Devices tab empty until the next samsungBridgeSyncLoop tick.
		OnReconnect: func(c *bridgehub.Client) { samsungBridgeSyncOnce(c, devices) },
		UIHTTP:      uiHandler,
	})
	if err != nil {
		log.Fatalf("hub connect: %v", err)
	}
	uiHandler.client = hubClient
	defer hubClient.Disconnect()

	log.Printf("samsung-bridge online (MDC/LAN); frame PNG pulls from hub %s", hubPlayAddr)

	go samsungBridgeSyncLoop(ctx, hubClient, devices)
	startSamsungOvernightScheduler(ctx, hub)

	<-ctx.Done()
	log.Println("samsung-bridge shutting down...")
	devices.Save()
	if err := samsungBattery.Save(); err != nil {
		log.Printf("warn: save samsung battery history: %v", err)
	}
}

func samsungBridgeSyncLoop(ctx context.Context, client *bridgehub.Client, reg *DeviceRegistry) {
	tick := time.NewTicker(10 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			samsungBridgeSyncOnce(client, reg)
		}
	}
}

func samsungBridgeSyncOnce(client *bridgehub.Client, reg *DeviceRegistry) {
	devs := bridgeDevicesFromRegistry(reg, DeviceTypeSamsung)
	_ = client.PublishDevices(devs)
	state, _ := json.Marshal(map[string]any{"devices": devs})
	_ = client.PublishUIState(protocol.UIStatePayload{
		Revision: int(time.Now().Unix()),
		State:    state,
	})
}

func handleSamsungBridgeCommand(ctx context.Context, hub *Hub, client *bridgehub.Client, cmd protocol.CmdPayload) {
	switch cmd.Cmd {
	case protocol.CmdDiscover:
		rec := &bridgeDiscoverRecorder{hub: hub, client: client}
		rec.runDiscover()
	case protocol.CmdDeviceTouch:
		var body protocol.DeviceTouchBody
		_ = json.Unmarshal(cmd.Body, &body)
		applySamsungDeviceTouch(hub, cmd.DeviceID, body)
	case protocol.CmdSendImage:
		var body protocol.SendImageBody
		if err := json.Unmarshal(cmd.Body, &body); err != nil {
			log.Printf("samsung-bridge send.image: bad body: %v", err)
			return
		}
		dev, ok := hub.devices.Get(cmd.DeviceID)
		if !ok || dev.Type != DeviceTypeSamsung {
			log.Printf("samsung-bridge send.image: device %q not found", cmd.DeviceID)
			if body.SendID != "" && client != nil {
				_ = client.PublishSendComplete(protocol.SendCompletePayload{
					SendID:   body.SendID,
					DeviceID: cmd.DeviceID,
					Success:  false,
					Detail:   "device not found on samsung-bridge",
				})
			}
			return
		}
		err := samsungSendGate.Run(ctx, cmd.DeviceID, func(jobCtx context.Context) error {
			return bridgeDeliverSamsungImage(jobCtx, hub, client, dev, body)
		})
		if err != nil {
			if errors.Is(err, errBridgeSendSuperseded) || errors.Is(err, context.Canceled) {
				log.Printf("samsung-bridge send.image: superseded device=%s image=%s", cmd.DeviceID, body.ImageID)
			} else {
				log.Printf("samsung-bridge send.image: %v", err)
			}
			if body.SendID != "" && client != nil {
				detail := err.Error()
				if errors.Is(err, errBridgeSendSuperseded) || errors.Is(err, context.Canceled) {
					detail = errBridgeSendSuperseded.Error()
				}
				_ = client.PublishSendComplete(protocol.SendCompletePayload{
					SendID:   body.SendID,
					DeviceID: dev.ID,
					Success:  false,
					Detail:   detail,
				})
			}
		}
	case protocol.CmdSamsungPush:
		var body struct {
			SendID string `json:"send_id,omitempty"`
		}
		_ = json.Unmarshal(cmd.Body, &body)
		dev, ok := hub.devices.Get(cmd.DeviceID)
		if !ok || dev.Type != DeviceTypeSamsung {
			log.Printf("samsung-bridge samsung.push: device %q not found", cmd.DeviceID)
			if body.SendID != "" && client != nil {
				_ = client.PublishSendComplete(protocol.SendCompletePayload{
					SendID:   body.SendID,
					DeviceID: cmd.DeviceID,
					Success:  false,
					Detail:   "device not found on samsung-bridge",
				})
			}
			return
		}
		err := samsungSendGate.Run(ctx, cmd.DeviceID, func(jobCtx context.Context) error {
			return bridgePushExistingSamsungPNG(jobCtx, hub, client, dev, body.SendID)
		})
		if err != nil {
			if errors.Is(err, errBridgeSendSuperseded) || errors.Is(err, context.Canceled) {
				log.Printf("samsung-bridge samsung.push: superseded device=%s", cmd.DeviceID)
			} else {
				log.Printf("samsung-bridge samsung.push: %v", err)
			}
			if body.SendID != "" && client != nil {
				detail := err.Error()
				if errors.Is(err, errBridgeSendSuperseded) || errors.Is(err, context.Canceled) {
					detail = errBridgeSendSuperseded.Error()
				}
				_ = client.PublishSendComplete(protocol.SendCompletePayload{
					SendID:   body.SendID,
					DeviceID: dev.ID,
					Success:  false,
					Detail:   detail,
				})
			}
		}
	case protocol.CmdSamsungWake:
		dev, ok := hub.devices.Get(cmd.DeviceID)
		if !ok || dev.Type != DeviceTypeSamsung {
			log.Printf("samsung-bridge samsung.wake: device %q not found", cmd.DeviceID)
			return
		}
		if err := bridgeWakeSamsung(hub, client, dev); err != nil {
			log.Printf("samsung-bridge samsung.wake: %v", err)
		}
	case protocol.CmdSamsungSleep:
		dev, ok := hub.devices.Get(cmd.DeviceID)
		if !ok || dev.Type != DeviceTypeSamsung {
			log.Printf("samsung-bridge samsung.sleep: device %q not found", cmd.DeviceID)
			return
		}
		if err := bridgeSleepSamsung(hub, dev); err != nil {
			log.Printf("samsung-bridge samsung.sleep: %v", err)
		}
	default:
		log.Printf("samsung-bridge: unhandled cmd %q", cmd.Cmd)
	}
	if client != nil {
		_ = client.PublishDevices(bridgeDevicesFromRegistry(hub.devices, DeviceTypeSamsung))
	}
}

// samsungSendGate serializes encode+push per frame so a newer send cannot be
// overwritten by an older in-flight encode finishing later.
var samsungSendGate bridgeDeviceGate

func bridgeDeliverSamsungImage(ctx context.Context, hub *Hub, client *bridgehub.Client, dev *Device, body protocol.SendImageBody) error {
	pngData, err := bridgeEncodeSamsung(ctx, hub, body, dev)
	if err != nil {
		return fmt.Errorf("encode: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("%w: %v", errBridgeSendSuperseded, err)
	}
	frameID := SamsungFrameID(dev)
	if err := hub.samsung.writePNGLocked(frameID, pngData); err != nil {
		return fmt.Errorf("cache: %w", err)
	}
	etag, _, _ := hub.samsung.PNGInfo(frameID)
	log.Printf("samsung-bridge cache write frame=%s png=%dB etag=%s", frameID, len(pngData), etag)

	if body.SendID != "" && client != nil {
		if err := client.PublishSendComplete(protocol.SendCompletePayload{
			SendID:   body.SendID,
			DeviceID: dev.ID,
			Success:  true,
			Phase:    "bound",
			FrameID:  frameID,
			ETag:     etag,
		}); err != nil {
			log.Printf("samsung-bridge send.complete bound: %v", err)
		}
	}

	if err := bridgeProbeAndPushSamsung(ctx, hub, client, dev, frameID, body.SendID, len(pngData)); err != nil {
		return err
	}
	hub.devices.SetLastImage(dev.ID, body.ImageID, body.OverlayToken)
	return nil
}

// bridgePushExistingSamsungPNG MDC-pushes a PNG already written to the hub disk cache
// (UI push / calibration). Same InkJoy pattern: hub owns bytes; bridge owns LAN notify.
func bridgePushExistingSamsungPNG(ctx context.Context, hub *Hub, client *bridgehub.Client, dev *Device, sendID string) error {
	frameID := SamsungFrameID(dev)
	etag, _, ok := hub.samsung.PNGInfo(frameID)
	if !ok {
		return fmt.Errorf("no image for frame %s", frameID)
	}
	pngBytes := 0
	if fi, err := os.Stat(hub.samsung.pngPath(frameID)); err == nil {
		pngBytes = int(fi.Size())
	}
	if sendID != "" && client != nil {
		if err := client.PublishSendComplete(protocol.SendCompletePayload{
			SendID:   sendID,
			DeviceID: dev.ID,
			Success:  true,
			Phase:    "bound",
			FrameID:  frameID,
			ETag:     etag,
		}); err != nil {
			log.Printf("samsung-bridge send.complete bound: %v", err)
		}
	}
	return bridgeProbeAndPushSamsung(ctx, hub, client, dev, frameID, sendID, pngBytes)
}

func bridgeProbeAndPushSamsung(ctx context.Context, hub *Hub, client *bridgehub.Client, dev *Device, frameID, sendID string, pngBytes int) error {
	// Wake target keeps LastIP when MDC is down (network/deep sleep). Requiring a live
	// probe here would rediscover, miss an asleep frame, and never reach PushSamsungContent's
	// remote/manual wake — or the manual-wake notify.
	target, err := hub.ensureSamsungWakeTarget(dev)
	if err != nil {
		publishSamsungManualWakeNotify(client, dev.ID)
		return fmt.Errorf("reachability: %w", err)
	}
	dev = target
	imgURL := samsungImageURL(hub.serverAddr, dev.IP, frameID)
	probeCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	err = ProbeSamsungHubURL(probeCtx, imgURL, int64(pngBytes))
	cancel()
	if err != nil {
		return fmt.Errorf("hub cache probe %s: %w", imgURL, err)
	}
	log.Printf("samsung-bridge hub cache probe ok frame=%s url=%s", frameID, imgURL)

	if err := pushSamsungFrameReportingProgress(hub, client, frameID, dev, sendID, ctx); err != nil {
		return fmt.Errorf("push: %w", err)
	}
	return nil
}

func bridgeWakeSamsung(hub *Hub, client *bridgehub.Client, dev *Device) error {
	frameID := SamsungFrameID(dev)
	mac := hub.samsungWakeMAC(frameID, dev)
	if mac == "" {
		return fmt.Errorf("wifi MAC required for wake")
	}
	target, err := hub.ensureSamsungWakeTarget(dev)
	if err != nil {
		publishSamsungManualWakeNotify(client, dev.ID)
		return err
	}
	dev = target
	ip := dev.IP
	logOutbound("samsung.wake start id=%s ip=%s", dev.ID, ip)
	if err := WakeSamsungDisplay(ip, dev.MDCPin, mac); err != nil {
		if errors.Is(err, errMDCForeignHost) {
			// Stale DHCP: host at last IP answered but isn't MDC — rediscover.
			if reached, err2 := hub.ensureSamsungReachable(dev); err2 == nil && reached.IP != "" && reached.IP != ip {
				logOutbound("samsung.wake retry id=%s ip=%s (was %s)", dev.ID, reached.IP, ip)
				if err3 := WakeSamsungDisplay(reached.IP, reached.MDCPin, mac); err3 != nil {
					publishSamsungManualWakeNotify(client, dev.ID)
					return err3
				}
				dev = reached
				ip = reached.IP
			} else {
				publishSamsungManualWakeNotify(client, dev.ID)
				if err2 != nil {
					return err2
				}
				return err
			}
		} else {
			// Host still down after remote wake — need button, not rediscovery.
			logOutbound("samsung.wake remote failed id=%s ip=%s — manual wake", dev.ID, ip)
			publishSamsungManualWakeNotify(client, dev.ID)
			return err
		}
	}
	hub.devices.TouchSamsung(ip, "mdc_wake")
	hub.maybeClearSamsungDeepSleepOnFrameContact(frameID)
	_ = hub.devices.Save()
	logOutbound("samsung.wake ok id=%s ip=%s", dev.ID, ip)
	return nil
}

func bridgeSleepSamsung(hub *Hub, dev *Device) error {
	logOutbound("samsung.sleep start id=%s", dev.ID)
	reachable, err := hub.ensureSamsungReachable(dev)
	if err != nil {
		return err
	}
	dev = reachable
	if err := hub.sleepSamsungDisplay(dev.IP, dev.MDCPin); err != nil {
		return err
	}
	logOutbound("samsung.sleep ok id=%s ip=%s", dev.ID, dev.IP)
	return nil
}

// pushSamsungFrameReportingProgress relays hub.pushSamsungFrameWithProgress's wake-wait
// attempts to the hub as non-terminal "retrying" SendCompletePayloads, so GET
// /api/send/{sendId} reflects real progress (see send_delivery.go's IncrementRetry) while a
// frame in deep sleep waits — up to mdcManualWakeTimeout (samsung_mdc.go, 5 minutes) — for
// someone to hold its power button for ~3s. When remote wake gives up and the manual phase
// starts, also fires a one-shot protocol.EventNotify toast so the user sees the button hint
// even if they aren't watching send progress.
func pushSamsungFrameReportingProgress(hub *Hub, client *bridgehub.Client, frameID string, dev *Device, sendID string, ctx context.Context) error {
	notifiedManual := false
	return hub.pushSamsungFrameWithProgressCtx(ctx, frameID, dev, func(phase string, attempt int) {
		if phase == wakePhaseManual && !notifiedManual {
			notifiedManual = true
			publishSamsungManualWakeNotify(client, dev.ID)
		}
		if sendID == "" || client == nil {
			return
		}
		detail := "waking frame remotely"
		if phase == wakePhaseManual {
			detail = "waiting for frame to wake"
		}
		if pubErr := client.PublishSendComplete(protocol.SendCompletePayload{
			SendID:   sendID,
			DeviceID: dev.ID,
			Success:  true, // not terminal — see Phase
			Phase:    "retrying",
			Detail:   detail,
		}); pubErr != nil {
			log.Printf("samsung-bridge send.complete retrying: %v", pubErr)
		}
	})
}

const samsungManualWakeNotifyMsg = "Press power button on frame for 3s to wake frame"

func publishSamsungManualWakeNotify(client *bridgehub.Client, deviceID string) {
	if client == nil || deviceID == "" {
		return
	}
	closable := true
	if err := client.PublishNotify(protocol.NotifyBody{
		ID:       "samsung-wake-" + deviceID,
		Message:  samsungManualWakeNotifyMsg,
		DeviceID: deviceID,
		Closable: &closable,
	}); err != nil {
		log.Printf("samsung-bridge notify manual wake: %v", err)
	}
}

type bridgeDiscoverRecorder struct {
	hub    *Hub
	client *bridgehub.Client
}

func (b *bridgeDiscoverRecorder) runDiscover() {
	logOutbound("discover start subnets=%v", discoverSubnets)
	frames, ssdpSeen, err := DiscoverPhotoFrames(0)
	if err != nil {
		log.Printf("discover: %v", err)
		logOutbound("discover fail err=%v", err)
		return
	}
	n := 0
	for _, sd := range frames {
		if b.hub.ingestDiscoveredSamsung(sd) != nil {
			n++
		}
	}
	_ = b.hub.devices.Save()
	log.Printf("discover: ssdp=%d frames=%d", ssdpSeen, n)
	logOutbound("discover done ssdp=%d frames=%d", ssdpSeen, n)
	if b.client != nil {
		_ = b.client.PublishDevices(bridgeDevicesFromRegistry(b.hub.devices, DeviceTypeSamsung))
	}
}
