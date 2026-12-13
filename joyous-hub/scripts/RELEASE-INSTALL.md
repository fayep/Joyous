# Installing Joyous

This archive has the hub and its four bridges in `bin/`:

| Binary | Does |
|---|---|
| `joyous-hub` | Web UI (`http://<host>:18080`), photo library, rendering, frame registry |
| `inkjoy-bridge` | InkJoy frames and the Seeed/GooDisplay clones (MQTT; Bluetooth for setup) |
| `samsung-bridge` | Samsung E-Paper frames |
| `nixplay-bridge` | Nixplay frames |
| `remarkable-bridge` | reMarkable Paper Pro tablets (over SSH; needs rm-print on the tablet) |

Run the hub plus the bridges for the frames you have.

**Nixplay:** set `keychain_account` (your Nixplay email) in `nixplay-config.yaml`, then run `nixplay-bridge -set-password` once. It saves the password in the system credential store: the macOS Keychain, the Secret Service on Linux (GNOME Keyring or KWallet), or Windows Credential Manager.

Each binary reads its settings from your config folder:

- **macOS:** `~/Library/Application Support/Joyous/`
- **Linux:** `~/.config/Joyous/`
- **Windows:** `%AppData%\Joyous\`

The settings files are `config.yaml` (hub), `inkjoy-config.yaml`, `samsung-config.yaml`, `nixplay-config.yaml` and `remarkable-config.yaml`. Start from the matching `*.yaml.example` in this archive. A missing file means defaults; `-config <path>` points a binary at another file.

## macOS (Apple silicon): Joyous.app

The easiest way: download `Joyous-<version>-macos-arm64.dmg` from the release,
open it, and drag **Joyous** to Applications. Open it once: a photo-frame icon
appears in the menu bar, the hub starts, and the web UI opens. Use the menu to
turn on the bridges for your frames (InkJoy, Samsung, Nixplay, reMarkable),
and to open the settings folder or the logs (`~/Library/Logs/Joyous`). macOS
asks once, for Joyous, before it uses Bluetooth or the local network.

The hub and bridges keep running after you quit the menu, and start again at
login. Settings and the photo library live in
`~/Library/Application Support/Joyous/`, as with the archive install below.

If you installed Joyous with `install-local.sh` before, run
`./scripts/uninstall-local.sh` from that install first: the app's services
use the same ports.

## macOS (Apple silicon): archive and scripts

1. Unpack the archive to `~/joyous-hub` and clear the download quarantine:
   ```
   xattr -dr com.apple.quarantine ~/joyous-hub
   ```
2. Install the hub, plus any bridges you need, as login services:
   ```
   cd ~/joyous-hub
   SKIP_BUILD=1 WITH_INKJOY=1 WITH_SAMSUNG=1 ./scripts/install-local.sh
   ```
   Options:
   - `WITH_NIXPLAY=1` adds the Nixplay bridge.
   - `WITH_REMARKABLE=1` adds the reMarkable bridge. It copies over SSH as the installing user, so that user's key must be on the tablet.
   - `DATA_DIR=...` moves the photo library. The default is `~/Library/Application Support/Joyous/data`.
   - `DISCOVER_SUBNETS=192.168.1` sets your LAN prefix for finding Samsung frames.

   The installer wraps each binary in an app bundle, so macOS can ask for Local Network and Bluetooth access. It also starts each one as a login service.

   `./scripts/uninstall-local.sh` removes them.

## Linux: .deb (Debian, Ubuntu, Raspberry Pi OS)

```
sudo apt install ./joyous_<version>_arm64.deb     # or _amd64
```

This creates a `joyous` system user, puts the settings in `/etc/joyous/` and
the library in `/var/lib/joyous/`, and starts the hub as a systemd service.
Turn on the bridges you need, for example:

```
sudo systemctl enable --now joyous-inkjoy-bridge joyous-samsung-bridge
```

Logs are in the journal (`journalctl -u joyous-hub -f`). See
`/usr/share/doc/joyous/README.md` for Nixplay and reMarkable setup.

## Linux: archive

```
mkdir -p ~/.config/Joyous
cp config.yaml.example ~/.config/Joyous/config.yaml   # then edit data_dir, server_addr
./bin/joyous-hub &
./bin/inkjoy-bridge &      # and/or samsung-bridge, nixplay-bridge, remarkable-bridge
```

For a long-running install, give each binary a systemd user service.

Bluetooth uses BlueZ. Samsung discovery uses SSDP multicast, so in Docker use the host network. The hub is also published as an image:

```
docker run -d --network host -v /path/to/library:/data \
  ghcr.io/fayep/joyous-hub:latest --data-dir=/data --listen-http=:18080
```

## Windows

Copy `config.yaml.example` to `%AppData%\Joyous\config.yaml` and edit `data_dir` and `server_addr`. Then run `bin\joyous-hub.exe` and the bridges you need.

Allow them through Windows Firewall when asked: frames connect in to MQTT and HTTP.

## Next

Open `http://<host>:18080`, then connect your frames: see the frame setup guide at https://github.com/fayep/Joyous/blob/main/docs/frame-setup.md.

Joyous is free software under the GNU AGPL v3 (`LICENSE`). Bundled third-party components and their licences are listed in `THIRD_PARTY_NOTICES.md`.
