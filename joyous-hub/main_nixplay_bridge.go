//go:build nixplaybridge

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image/jpeg"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"joyous-hub/bridgehub"
	"joyous-hub/internal/linkmeta"
	"joyous-hub/nixplaybridge"
	"joyous-hub/protocol"

	"golang.org/x/term"
)

// playlistRefreshInterval is how often the bridge re-lists Nixplay galleries
// in the background. Playlists change rarely, so this doesn't need to be
// fast — the hub also re-triggers a refresh on demand via CmdDiscover.
const playlistRefreshInterval = 5 * time.Minute

func main() {
	cfgPath := configPathFromArgs(os.Args)
	if cfgPath == "" {
		var err error
		cfgPath, err = DefaultNixplayConfigPath()
		if err != nil {
			log.Fatalf("config path: %v", err)
		}
	}
	fileCfg, err := LoadNixplayBridgeConfig(cfgPath)
	if err != nil {
		log.Fatalf("config: %v", err)
	}
	if _, err := os.Stat(cfgPath); err == nil {
		log.Printf("config: %s", cfgPath)
	}

	if hasArg(os.Args, "-set-password") {
		if err := setNixplayPassword(fileCfg); err != nil {
			log.Fatalf("set password: %v", err)
		}
		return
	}

	startBridgeLogging(fileCfg.LogDir)
	log.Printf("nixplay-bridge version %s", linkmeta.Version)

	creds, err := nixplaybridge.LoadCredentials(fileCfg.KeychainService, fileCfg.KeychainAccount)
	if err != nil {
		log.Fatalf("nixplay credentials: %v (store the password with: nixplay-bridge -set-password)", err)
	}

	nx := nixplaybridge.NewClient(creds.Email, creds.Password)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := nx.SignIn(ctx); err != nil {
		log.Fatalf("nixplay signin: %v", err)
	}
	log.Printf("nixplay-bridge signed in as %s", creds.Email)

	bridgeID := fileCfg.BridgeID
	if bridgeID == "" {
		bridgeID = protocol.KindNixplay
	}

	dataDir := fileCfg.DataDir
	if dataDir == "" {
		dataDir = "./data-nixplay"
	}
	hidden := nixplaybridge.NewHiddenStore(dataDir)
	if err := hidden.Load(); err != nil {
		log.Printf("warn: load hidden galleries: %v", err)
	}

	state := &nixplayBridgeState{nx: nx, hubHTTP: fileCfg.HubHTTP, hidden: hidden}

	var hubClient *bridgehub.Client
	republish := func() { refreshNixplayPlaylists(ctx, state, hubClient) }
	mux := http.NewServeMux()
	bridgeUI := newNixplayBridgeUI(mux, state, hidden, republish)

	hubClient, err = bridgehub.Connect(bridgehub.ClientConfig{
		HubMQTT:  fileCfg.HubMQTT,
		BridgeID: bridgeID,
		Kind:     protocol.KindNixplay,
		Hello: protocol.HelloPayload{
			Kind:         protocol.KindNixplay,
			Capabilities: []string{protocol.CapConfigUI},
		},
		OnCommand: func(cmd protocol.CmdPayload) {
			handleNixplayBridgeCommand(ctx, state, hubClient, cmd)
		},
		// Gratuitously republish devices on every (re)connect — including the first — so a hub
		// restart (which drops the in-process broker's retained device state) doesn't leave the
		// Devices tab empty until the next 5-minute playlistRefreshInterval tick.
		OnReconnect: func(c *bridgehub.Client) { refreshNixplayPlaylists(ctx, state, c) },
		UIHTTP:      bridgeUI,
	})
	if err != nil {
		log.Fatalf("hub connect: %v", err)
	}
	defer hubClient.Disconnect()

	go func() {
		tick := time.NewTicker(playlistRefreshInterval)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				refreshNixplayPlaylists(ctx, state, hubClient)
			}
		}
	}()

	<-ctx.Done()
	log.Println("nixplay-bridge shutting down...")
}

// nixplayBridgeState is the bridge's in-memory view of the Nixplay account.
type nixplayBridgeState struct {
	nx      *nixplaybridge.Client
	hubHTTP string
	hidden  *nixplaybridge.HiddenStore
}

// refreshNixplayPlaylists re-lists galleries and republishes the devices.sync
// snapshot. Hidden galleries (see nixplay_bridge_ui.go) are simply omitted —
// SyncBridgeDevices on the hub deletes any bridge-owned device not present in
// a fresh snapshot, so leaving one out is enough to remove it from Devices/Send.
func refreshNixplayPlaylists(ctx context.Context, state *nixplayBridgeState, client *bridgehub.Client) {
	playlists, err := state.nx.ListPlaylists(ctx)
	if err != nil {
		log.Printf("nixplay-bridge: list playlists: %v", err)
		return
	}
	devs := make([]protocol.BridgeDevice, 0, len(playlists))
	hiddenCount := 0
	for _, p := range playlists {
		if state.hidden != nil && state.hidden.IsHidden(p.ID) {
			hiddenCount++
			continue
		}
		devs = append(devs, protocol.BridgeDevice{
			ID:        p.ID,
			Type:      protocol.KindNixplay,
			Name:      p.Name,
			Connected: true,
			LastSeen:  time.Now().UTC(),
		})
	}
	if client != nil {
		if err := client.PublishDevices(devs); err != nil {
			log.Printf("nixplay-bridge: publish devices: %v", err)
		}
	}
	log.Printf("nixplay-bridge: %d gallery(s) (%d hidden)", len(devs), hiddenCount)
}

func handleNixplayBridgeCommand(ctx context.Context, state *nixplayBridgeState, client *bridgehub.Client, cmd protocol.CmdPayload) {
	switch cmd.Cmd {
	case protocol.CmdDiscover:
		refreshNixplayPlaylists(ctx, state, client)
	case protocol.CmdSendImage:
		var body protocol.SendImageBody
		if err := json.Unmarshal(cmd.Body, &body); err != nil {
			log.Printf("nixplay-bridge send.image: bad body: %v", err)
			return
		}
		err := deliverNixplayImage(ctx, state, body, cmd.DeviceID)
		if client != nil && body.SendID != "" {
			complete := protocol.SendCompletePayload{
				SendID:   body.SendID,
				DeviceID: cmd.DeviceID,
				Success:  err == nil,
			}
			if err != nil {
				complete.Detail = err.Error()
			}
			if pubErr := client.PublishSendComplete(complete); pubErr != nil {
				log.Printf("nixplay-bridge send.complete: %v", pubErr)
			}
		}
		if err != nil {
			log.Printf("nixplay-bridge send.image: %v", err)
		}
	default:
		log.Printf("nixplay-bridge: unhandled cmd %q", cmd.Cmd)
	}
}

func deliverNixplayImage(ctx context.Context, state *nixplayBridgeState, body protocol.SendImageBody, playlistID string) error {
	uploadCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	meta, raw, err := fetchHubImage(uploadCtx, body.HubBaseURL, body.ImageID)
	if err != nil {
		return err
	}
	fileName := meta.Name
	if fileName == "" {
		fileName = body.ImageID + ".jpg"
	}
	jpegData, jpegName, err := ensureNixplayJPEG(raw, fileName, meta.RotateOverride)
	if err != nil {
		return fmt.Errorf("prepare image: %w", err)
	}
	return state.nx.UploadPhoto(uploadCtx, playlistID, jpegName, jpegData)
}

// ensureNixplayJPEG returns data as JPEG bytes, converting HEIC (or anything else
// decodeAnyImage understands) if needed. Nixplay's upload API requires fileType
// "image/jpeg" — album originals are sometimes HEIC (iPhone photos).
//
// Always re-encodes through decodeAnyImage, even when the original is already a JPEG:
// decodeAnyImage bakes EXIF orientation into the pixels (applyExifOrientation), and Nixplay's
// frame rendering does not reliably honor an EXIF orientation tag left in the uploaded JPEG —
// a source JPEG forwarded as-is (the previous shortcut here) could come out rotated on the
// physical frame even though every other viewer displays it correctly. rotateOverride (see
// ImageMeta.RotateOverride) applies any additional correction the user or the nixplay-rotation
// batch fix has set — needed for imports whose rotation lived only in a source app's own
// database, never in EXIF (see the rotate_override field's doc comment in images.go).
func ensureNixplayJPEG(data []byte, fileName string, rotateOverride int) ([]byte, string, error) {
	img, err := decodeAnyImage(data)
	if err != nil {
		return nil, "", fmt.Errorf("decode %s: %w", fileName, err)
	}
	img = applyRotateOverride(img, rotateOverride)
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 90}); err != nil {
		return nil, "", fmt.Errorf("encode jpeg: %w", err)
	}
	newName := strings.TrimSuffix(fileName, filepath.Ext(fileName)) + ".jpg"
	return buf.Bytes(), newName, nil
}

// hasArg reports whether flag appears in args, with one or two leading dashes.
func hasArg(args []string, flag string) bool {
	for _, a := range args[1:] {
		if a == flag || a == "-"+flag {
			return true
		}
	}
	return false
}

// setNixplayPassword prompts for the Nixplay account password without echo
// and stores it in the system credential store for keychain_account.
func setNixplayPassword(cfg NixplayBridgeConfig) error {
	if !term.IsTerminal(int(os.Stdin.Fd())) {
		return fmt.Errorf("run it in a terminal so the password can be typed without echo")
	}
	fmt.Fprintf(os.Stderr, "Nixplay password for %s: ", cfg.KeychainAccount)
	pw, err := term.ReadPassword(int(os.Stdin.Fd()))
	fmt.Fprintln(os.Stderr)
	if err != nil {
		return err
	}
	if err := nixplaybridge.SaveCredentials(cfg.KeychainService, cfg.KeychainAccount, string(pw)); err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "Saved to the system credential store (service %q).\n", cfg.KeychainService)
	return nil
}
