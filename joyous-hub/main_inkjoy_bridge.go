//go:build inkjoybridge

package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"joyous-hub/bridgehub"
	"joyous-hub/inkjoybridge"
	"joyous-hub/internal/linkmeta"
	"joyous-hub/protocol"
)

func main() {
	cfgPath := configPathFromArgs(os.Args)
	if cfgPath == "" {
		var err error
		cfgPath, err = DefaultInkJoyConfigPath()
		if err != nil {
			log.Fatalf("config path: %v", err)
		}
	}
	fileCfg, err := LoadInkJoyBridgeConfig(cfgPath)
	if err != nil {
		log.Fatalf("config: %v", err)
	}
	if _, err := os.Stat(cfgPath); err == nil {
		log.Printf("config: %s", cfgPath)
	}
	applyInkJoyEnvOverrides(&fileCfg)

	hubMQTT := flag.String("hub-mqtt", fileCfg.HubMQTT, "hub joyous MQTT broker")
	bridgeID := flag.String("bridge-id", fileCfg.BridgeID, "bridge id announced to hub")
	listenMQTT := flag.String("listen-mqtt", fileCfg.ListenMQTT, "InkJoy frame MQTT broker")
	hubHTTP := flag.String("hub-http", fileCfg.HubHTTP, "Joyous hub HTTP base URL for play relay")
	serverAddr := flag.String("server-addr", fileCfg.ServerAddr, "hostname:port shown to frames for image URLs and BLE adopt")
	publicHTTPSURL := flag.String("public-https-url", fileCfg.PublicHTTPSURL, "hub HTTPS base URL with a publicly trusted certificate, for relayed waveform files")
	upstream := flag.String("upstream", fileCfg.Upstream, "InkJoy cloud MQTT broker")
	upstreamUsr := flag.String("upstream-usr", fileCfg.UpstreamUsr, "cloud MQTT username")
	upstreamPwd := flag.String("upstream-pwd", fileCfg.UpstreamPwd, "cloud MQTT password")
	upstreamAllow := flag.String("upstream-allow", fileCfg.UpstreamAllow, "frame→cloud allow list")
	downstreamAllow := flag.String("downstream-allow", fileCfg.DownstreamAllow, "cloud→frame allow list")
	intercept := flag.String("intercept", fileCfg.Intercept, "intercept list")
	dataDir := flag.String("data-dir", fileCfg.DataDir, "bridge data directory")
	hubDataDir := flag.String("hub-data-dir", fileCfg.HubDataDir, "hub data directory (play relay cache + device import)")
	captureDir := flag.String("capture-dir", fileCfg.CaptureDir, "MQTT capture dir (auto/off)")
	otaDir := flag.String("ota-dir", fileCfg.OTADir, "OTA capture dir (auto/off)")
	logDir := flag.String("log-dir", fileCfg.LogDir, "append logs to stdout.log and stderr.log in this directory")
	flag.String("config", cfgPath, "config file")
	flag.Parse()
	startBridgeLogging(*logDir)

	if *bridgeID == "" {
		*bridgeID = protocol.KindInkJoy
	}
	*hubDataDir = reconcileHubDataDir(*hubDataDir)
	if *upstreamUsr == "" {
		*upstreamUsr = os.Getenv("INKJOY_MQTT_USER")
	}
	if *upstreamPwd == "" {
		*upstreamPwd = os.Getenv("INKJOY_MQTT_PASSWORD")
	}
	if err := os.MkdirAll(*dataDir, 0755); err != nil {
		log.Fatalf("data-dir: %v", err)
	}

	log.Printf("inkjoy-bridge version %s", linkmeta.Version)

	registryDir := bridgeRegistryDir(*dataDir, *hubDataDir, "inkjoy")
	if err := os.MkdirAll(registryDir, 0755); err != nil {
		log.Fatalf("device registry dir: %v", err)
	}
	devices := NewDeviceRegistry(registryDir)
	if err := devices.Load(); err != nil {
		log.Printf("warn: load devices: %v", err)
	}
	if n, err := devices.ImportInkJoyFrom(*hubDataDir); err != nil {
		log.Printf("warn: import hub InkJoy devices: %v", err)
	} else if n > 0 {
		log.Printf("imported %d InkJoy device(s) from hub data dir %s", n, *hubDataDir)
		if err := devices.Save(); err != nil {
			log.Printf("warn: save imported devices: %v", err)
		}
	}
	capture := NewMessageCapture(
		resolveCaptureDir(*captureDir, *dataDir),
		inkjoybridge.ParseAllowList(*upstreamAllow),
		inkjoybridge.ParseAllowList(*downstreamAllow),
		inkjoybridge.ParseAllowList(*intercept),
	)
	otaCapture := NewOTACapture(resolveOTADir(*otaDir, *dataDir))
	mqttLog := NewMQTTLogBuffer(200)
	sendDelivery := NewSendDeliveryTracker()

	relayCacheDir := strings.TrimSpace(*hubDataDir)
	if relayCacheDir == "" {
		log.Printf("warn: hub_data_dir unset; cloud play relay cache stays in bridge data_dir (frames may not fetch it)")
		relayCacheDir = *dataDir
	}
	hubInkjoyCache := NewInkJoyCache(relayCacheDir)
	hubPlayAddr := hubHTTPHostPort(*hubHTTP)
	hubPlayIP := resolvedLANIP(hubPlayAddr)

	imageStore, err := NewImageStoreE(*dataDir)
	if err != nil {
		log.Fatalf("image store: %v", err)
	}
	overlayStore := NewOverlayStore(*dataDir)
	displayPreview := NewDisplayPreviewStore(*dataDir)
	encodeHub := &Hub{
		images:     imageStore,
		overlay:    overlayStore,
		serverAddr: hubPlayAddr,
		hubIP:      hubPlayIP,
	}

	relay := &playRelayAdapter{hub: &Hub{
		inkjoy:         hubInkjoyCache,
		publicHTTPSURL: *publicHTTPSURL,
		serverAddr:     hubPlayAddr,
		hubIP:          hubPlayIP,
		devices:        devices,
		displayPreview: displayPreview,
		images:         imageStore,
	}}
	deviceEvents := &inkjoyDeviceAdapter{reg: devices}
	srv := inkjoybridge.NewServer(inkjoybridge.Config{
		ListenMQTT:      *listenMQTT,
		Upstream:        *upstream,
		UpstreamUsr:     *upstreamUsr,
		UpstreamPwd:     *upstreamPwd,
		UpstreamAllow:   inkjoybridge.ParseAllowList(*upstreamAllow),
		DownstreamAllow: inkjoybridge.ParseAllowList(*downstreamAllow),
		Intercept:       inkjoybridge.ParseAllowList(*intercept),
		Devices:         deviceEvents,
		PlayRelay:       relay,
		Capture:         &captureAdapter{c: capture},
		OTA:             &otaAdapter{o: otaCapture},
		MQTTLog:         &mqttLogAdapter{l: mqttLog},
	})
	deviceEvents.srv = srv
	inkjoyRetry := NewInkJoySendRetry(&Hub{
		devices: devices, sendDelivery: sendDelivery, publisher: srvPublisher{srv: srv},
		// overlay/images are wired so a hub-mode retry (r.resend unset)
		// can still rebuild an overlay-enabled send body — buildSendImageBody
		// hard-errors on a nil h.overlay when the entry's overlayToken is set.
		overlay: overlayStore, images: imageStore,
	})
	deviceEvents.retry = inkjoyRetry
	srv.SetInjectedPlayCheck(isInjectedPlay, func(ackMsgid string, result int) {
		inkjoyRetry.OnPlayAck(ackMsgid, result)
	})

	mqttHost := bridgeMQTTHost(*listenMQTT, *serverAddr)
	mqttPort := bridgeMQTTPort(*listenMQTT)
	mux := http.NewServeMux()
	bridgeUI := newInkJoyBridgeUI(mux, devices, hubInkjoyCache, srv, mqttLog, mqttHost, mqttPort)
	bridgeUI.current = relay.hub
	_ = bridgeUI

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	var hubClient *bridgehub.Client
	var connectErr error
	hubClient, connectErr = bridgehub.Connect(bridgehub.ClientConfig{
		HubMQTT:  *hubMQTT,
		BridgeID: *bridgeID,
		Kind:     protocol.KindInkJoy,
		Hello: protocol.HelloPayload{
			Kind:         protocol.KindInkJoy,
			Capabilities: []string{protocol.CapConfigUI},
			ListenMQTT:   *listenMQTT,
		},
		UIHTTP: bridgeUI,
		OnCommand: func(cmd protocol.CmdPayload) {
			handleInkJoyBridgeCommand(ctx, srv, encodeHub, devices, sendDelivery, inkjoyRetry, hubInkjoyCache, hubClient, cmd)
		},
		// Gratuitously republish devices on every (re)connect — including the first — so a hub
		// restart (which drops the in-process broker's retained device state) doesn't leave the
		// Devices tab empty until the next inkjoyBridgeSyncLoop tick.
		OnReconnect: func(c *bridgehub.Client) { inkjoyBridgeSyncOnce(c, devices) },
	})
	if connectErr != nil {
		log.Fatalf("hub connect: %v", connectErr)
	}
	defer hubClient.Disconnect()

	inkjoyRetry.SetSendCompleteNotifier(func(body protocol.SendCompletePayload) {
		if err := hubClient.PublishSendComplete(body); err != nil {
			log.Printf("inkjoy-bridge send.complete publish: %v", err)
		}
	})
	bridgeCtx := ctx
	inkjoyRetry.SetResender(func(entry *inkjoyRetryEntry) error {
		dev, ok := devices.Get(entry.deviceID)
		if !ok {
			return fmt.Errorf("device %q not found", entry.deviceID)
		}
		// Rebuild the full body via buildSendImageBody (the same
		// constructor a fresh send uses) rather than hand-assembling a
		// partial protocol.SendImageBody{} literal here -- a second,
		// independent construction site is exactly how this drifted out
		// of sync with the real one and silently dropped both Overlay and
		// OverlayWire on every retry (found 2026-08-13, chasing why a
		// device-embedded overlay wasn't showing up: it turned out an
		// earlier attempt in this same test had gone through a retry,
		// which used this literal and carried no overlay data at all).
		// Recomputes overlay config/weather/color-override fresh at retry
		// time instead of reusing what was captured at the original send
		// -- more correct than a stale snapshot, and this is the only
		// path that ever reaches here now, so there's nothing left to
		// drift.
		if entry.calibration != nil {
			body := protocol.SendImageBody{
				SendID:        entry.sendID,
				HubBaseURL:    entry.hubBaseURL,
				ColorOverride: entry.colorOverride,
				Transition:    dev.Transition,
				Calibration:   entry.calibration,
			}
			return bridgeDeliverInkJoyImage(bridgeCtx, srv, encodeHub, sendDelivery, inkjoyRetry, hubInkjoyCache, dev, body)
		}
		body, err := buildSendImageBody(encodeHub, dev, entry.imageID, entry.overlayToken, entry.sendID, nil, nil)
		if err != nil {
			return err
		}
		// The colour override is the hub's (the bridge's registry has none);
		// keep the one the hub sent with the original command.
		body.ColorOverride = entry.colorOverride
		return bridgeDeliverInkJoyImage(bridgeCtx, srv, encodeHub, sendDelivery, inkjoyRetry, hubInkjoyCache, dev, body)
	})

	if err := srv.Start(ctx); err != nil {
		log.Fatalf("inkjoy mqtt: %v", err)
	}
	log.Printf("inkjoy-bridge play relay via hub http://%s (cache %s)", hubPlayAddr, relayCacheDir)
	{
		probeCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
		err := VerifyInkjoyCacheServing(probeCtx, *hubHTTP)
		cancel()
		if err != nil {
			log.Printf("warn: hub inkjoy cache route check failed: %v (upgrade/restart joyous-hub before sending)", err)
		} else {
			log.Printf("hub inkjoy cache route check ok")
		}
	}

	go inkjoyBridgeSyncLoop(ctx, hubClient, devices)

	<-ctx.Done()
	log.Println("inkjoy-bridge shutting down...")
	devices.Save()
}

type srvPublisher struct{ srv *inkjoybridge.Server }

func (p srvPublisher) Publish(topic string, payload []byte) error {
	return p.srv.Publish(topic, payload)
}

func inkjoyBridgeSyncLoop(ctx context.Context, client *bridgehub.Client, reg *DeviceRegistry) {
	tick := time.NewTicker(5 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			inkjoyBridgeSyncOnce(client, reg)
		}
	}
}

func inkjoyBridgeSyncOnce(client *bridgehub.Client, reg *DeviceRegistry) {
	devs := bridgeDevicesFromRegistry(reg, DeviceTypeInkJoy)
	_ = client.PublishDevices(devs)
	_ = client.PublishUIState(protocol.UIStatePayload{
		Revision: int(time.Now().Unix()),
		State:    marshalBridgeUI(devs),
	})
}

func handleInkJoyBridgeCommand(
	ctx context.Context,
	srv *inkjoybridge.Server,
	encodeHub *Hub,
	devices *DeviceRegistry,
	sendDelivery *SendDeliveryTracker,
	inkjoyRetry *InkJoySendRetry,
	cache *InkJoyCache,
	hubClient *bridgehub.Client,
	cmd protocol.CmdPayload,
) {
	switch cmd.Cmd {
	case protocol.CmdSendImage:
		var body protocol.SendImageBody
		if err := json.Unmarshal(cmd.Body, &body); err != nil {
			log.Printf("inkjoy-bridge send.image: bad body: %v", err)
			return
		}
		dev, ok := devices.Get(cmd.DeviceID)
		if !ok || dev.Type != DeviceTypeInkJoy {
			return
		}
		if err := bridgeDeliverInkJoyImage(ctx, srv, encodeHub, sendDelivery, inkjoyRetry, cache, dev, body); err != nil {
			log.Printf("inkjoy-bridge send.image: %v", err)
			if body.SendID != "" && sendDelivery != nil {
				sendDelivery.Fail(body.SendID)
				if hubClient != nil {
					_ = hubClient.PublishSendComplete(protocol.SendCompletePayload{
						SendID:   body.SendID,
						DeviceID: dev.ID,
						Success:  false,
						Detail:   err.Error(),
					})
				}
			}
		}
	case protocol.CmdRefresh:
		dev, ok := devices.Get(cmd.DeviceID)
		if !ok {
			return
		}
		_ = srv.PublishToFrame(dev.MAC, buildImageRefreshPayload(dev.MAC))
	case protocol.CmdSleep:
		dev, ok := devices.Get(cmd.DeviceID)
		if !ok {
			return
		}
		_ = srv.PublishToFrame(dev.MAC, buildWifiSleepPayloadFromBody(dev.MAC, cmd.Body))
	case protocol.CmdSendOverlay:
		dev, ok := devices.Get(cmd.DeviceID)
		if !ok || dev.Type != DeviceTypeInkJoy {
			return
		}
		var body protocol.OverlaySendBody
		if err := json.Unmarshal(cmd.Body, &body); err != nil {
			log.Printf("inkjoy-bridge send.overlay: bad body: %v", err)
			return
		}
		_ = srv.PublishToFrame(dev.MAC, buildOverlayPayload(dev.MAC, body))
	case protocol.CmdRedirect:
		dev, ok := devices.Get(cmd.DeviceID)
		if !ok {
			return
		}
		var cfg inkjoybridge.UpstreamConfig
		if json.Unmarshal(cmd.Body, &cfg) == nil && cfg.Host != "" {
			_ = srv.PublishToFrame(dev.MAC, inkjoybridge.BuildMQTTConfigPayload(dev.MAC, cfg))
		}
	case "mqtt.publish":
		var body struct {
			Topic   string `json:"topic"`
			Payload string `json:"payload"`
		}
		_ = json.Unmarshal(cmd.Body, &body)
		_ = srv.Publish(body.Topic, []byte(body.Payload))
	default:
		log.Printf("inkjoy-bridge: unhandled cmd %q", cmd.Cmd)
	}
	if hubClient != nil {
		_ = hubClient.PublishDevices(bridgeDevicesFromRegistry(devices, DeviceTypeInkJoy))
	}
}

func bridgeDeliverInkJoyImage(
	ctx context.Context,
	srv *inkjoybridge.Server,
	encodeHub *Hub,
	sendDelivery *SendDeliveryTracker,
	inkjoyRetry *InkJoySendRetry,
	cache *InkJoyCache,
	dev *Device,
	body protocol.SendImageBody,
) error {
	// Baked-in overlay compositing is only for real InkJoy vendor hardware
	// (H:2/H:3) and any other hardware we don't specifically recognize as
	// our own -- never our own Seeed/GooDisplay clones (H:9/H:10), which
	// render overlay text themselves on-device instead (see body.OverlayWire
	// and Panel::drawOverlayLines). Cleared here, in this bridge-tagged
	// file where dev.HardwareModel is legitimately known, rather than as a
	// hardware check inside bridgeEncodeInkJoy itself (bridge_send.go has
	// no build tag and compiles into the hub binary too -- see this same
	// fix already made once for OverlayWire's own gating, 2026-08-13).
	// body is a value parameter, so this only affects the copy passed to
	// bridgeEncodeInkJoy below, not the caller's original.
	if inkjoybridge.LocalOnlyHardware(dev.HardwareModel) {
		body.OverlayToken = ""
		body.Overlay = nil
	}
	// useNativeDims: for our own clones (natively portrait-shaped panels),
	// skip the rotate90CCW-into-fixed-landscape-shape dance entirely for
	// portrait content -- encode straight to the swapped native dimensions
	// instead. Firmware only understands this from InkJoyNativeDimsProtocolT
	// onward (a distinct, higher threshold than InkJoyPNGProtocolT: fielded
	// firmware at exactly the PNG threshold supports PNG but only at the
	// fixed shape). See prepareInkJoyFrameFromRaw (bridge_send.go/images.go)
	// and Firmware/src/panel_tftespi.cpp's renderPngBytes nativeDims branch.
	useNativeDims := dev.Portrait &&
		inkjoybridge.LocalOnlyHardware(dev.HardwareModel) &&
		dev.ProtocolT >= inkjoybridge.InkJoyNativeDimsProtocolT
	body.NativeDims = useNativeDims
	// The 28.5"/H:3 panel uses a 2160x3060 single-plane 8bpp IJI3 format with a
	// bespoke scan transform, not the 10" hi/lo .bin. Decide here (tagged file,
	// dev.HardwareModel legitimately known) and let bridgeEncodeInkJoy act on
	// the flag alone -- same split as NativeDims above.
	body.InkJoy28 = dev.HardwareModel == inkjoybridge.HardwareModelInkJoy28
	bin, err := bridgeEncodeInkJoy(ctx, encodeHub, body, dev)
	if err != nil {
		return fmt.Errorf("encode: %w", err)
	}
	cacheName := inkjoyAlbumCacheName(body.ImageID, body.OverlayToken, dev.Portrait)
	if body.Calibration != nil {
		cacheName = calibrationPlayPrefix + ContentHash(bin)
	}

	// PNG/ContentCache (Firmware/include/content_cache.h) only for clone
	// firmware new enough to decode it -- see InkJoyPNGProtocolT. Real
	// InkJoy hardware and older clone builds always get .bin, unchanged.
	ext, cacheBytes, hash := ".bin", bin, ""
	if inkjoybridge.LocalOnlyHardware(dev.HardwareModel) && dev.ProtocolT >= inkjoybridge.InkJoyPNGProtocolT {
		colorOverride := protocolRGBToPalette(body.ColorOverride)
		palette := encodeHub.images.devicePaletteRGB(body.ImageID, colorOverride)
		if body.Calibration != nil {
			palette = paletteRGBBytesFromFloat(encodeHub.images.colorPipelineForMetaOverride(ImageMeta{}, colorOverride).InkJoyDisplay)
		}
		pw, ph := frameW, frameH
		if useNativeDims {
			pw, ph = frameH, frameW
		}
		png, err := EncodeIndexedPNG4(bin, pw, ph, palette)
		if err != nil {
			return fmt.Errorf("encode png: %w", err)
		}
		ext, cacheBytes, hash = ".png", png, ContentHash(bin)
	} else if !body.InkJoy28 {
		if cacheBytes, err = inkjoyBinPlayBytes(dev.HardwareModel, dev.Firmware, bin); err != nil {
			return fmt.Errorf("encode iji3: %w", err)
		}
	}

	saveCache := cache.SaveExt
	if body.Calibration != nil {
		saveCache = cache.SaveCalibration // one calibration play file per frame
	}
	if err := saveCache(dev.MAC, cacheName, ext, cacheBytes); err != nil {
		return fmt.Errorf("cache: %w", err)
	}
	cachePath := cache.extPath(dev.MAC, cacheName, ext)
	hubHost := dev.HubIP
	if hubHost == "" {
		hubHost = encodeHub.hubIP
	}
	imgURL := inkjoyPlayURLExt(body.HubBaseURL, dev.IP, dev.MAC, cacheName, hubHost, ext)
	log.Printf("[%s] cache write %s (%dB) play url %s hub_host=%s", dev.MAC, cachePath, len(cacheBytes), imgURL, hubHost)
	probeCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	err = ProbeHubURL(probeCtx, imgURL, int64(len(cacheBytes)))
	cancel()
	if err != nil {
		return fmt.Errorf("hub cache probe %s: %w", imgURL, err)
	}
	log.Printf("[%s] hub cache probe ok image=%s", dev.MAC, body.ImageID)
	reuseMsgid := ""
	if body.SendID != "" && sendDelivery != nil {
		reuseMsgid = sendDelivery.InkJoyMsgid(body.SendID)
	}
	// The hub attaches OverlayWire unconditionally (see buildSendImageBody's
	// own comment) -- deciding whether this specific device can actually
	// act on it belongs here, not there: this file is the one tagged
	// `inkjoybridge`, only ever compiled into the bridge binary, where
	// LocalOnlyHardware/dev.HardwareModel are legitimately known (this
	// dev came straight from the bridge's own registry, populated by real
	// login messages -- no hub-side sync involved at all).
	overlayWire := body.OverlayWire
	if overlayWire != nil && !inkjoybridge.LocalOnlyHardware(dev.HardwareModel) {
		overlayWire = nil
	}
	if overlayWire != nil && useNativeDims {
		overlayWire = nativizeOverlayWire(overlayWire, dev.Portrait)
	}
	payload, msgid := buildPlayPayload(dev.MAC, imgURL, reuseMsgid, hash, overlayWire)
	if body.SendID != "" && sendDelivery != nil {
		sendDelivery.BindInkJoy(body.SendID, msgid)
		if inkjoyRetry != nil && body.Calibration != nil {
			inkjoyRetry.TrackCalibrationFromBridge(body.SendID, dev.ID, body.HubBaseURL, body.ColorOverride, body.Calibration)
		} else if inkjoyRetry != nil {
			inkjoyRetry.TrackFromBridge(body.SendID, dev.ID, body.ImageID, body.OverlayToken, body.HubBaseURL, body.ColorOverride)
		}
	}
	registerInjectedPlay(msgid)
	if err := srv.PublishToFrame(dev.MAC, payload); err != nil {
		return err
	}
	return nil
}

// nativizeOverlayWire converts an OverlaySendBody already built in the
// fixed-landscape wire coordinate space (buildSendImageBody always calls
// overlayWireLines with nativeDims=false) into the native (upright,
// zero-rotation) coordinate space a native-dims device actually renders
// in, via overlayWireCoordNativize (overlay_wire.go -- see its own
// comment for the math and why the correction lives there, not here).
// Only ever called when portrait is true (useNativeDims requires
// dev.Portrait), so dw is always the swapped overlayMetricsDimensions
// width.
func nativizeOverlayWire(wire *protocol.OverlaySendBody, portrait bool) *protocol.OverlaySendBody {
	if wire == nil {
		return nil
	}
	dw, _ := overlayMetricsDimensions(frameW, frameH, portrait)
	out := &protocol.OverlaySendBody{}
	for _, ln := range wire.Lines {
		ln.X, ln.Y = overlayWireCoordNativize(ln.X, ln.Y, dw)
		out.Lines = append(out.Lines, ln)
	}
	if wire.Caption != nil {
		cap := *wire.Caption
		cap.X, cap.Y = overlayWireCoordNativize(cap.X, cap.Y, dw)
		out.Caption = &cap
	}
	return out
}
