# Joyous on Linux (.deb)

Installing the package creates a `joyous` system user, puts the settings in
`/etc/joyous/`, keeps the photo library in `/var/lib/joyous/`, and starts the
hub. Open `http://<this host>:18080`.

Turn on the bridges for the frames you have:

    sudo systemctl enable --now joyous-inkjoy-bridge      # InkJoy, Seeed, GooDisplay
    sudo systemctl enable --now joyous-samsung-bridge     # Samsung E-Paper
    sudo systemctl enable --now joyous-remarkable-bridge  # reMarkable Paper Pro
    sudo systemctl enable --now joyous-nixplay-bridge     # Nixplay (see below)

Logs: `journalctl -u joyous-hub -f` (or `-u joyous-inkjoy-bridge` and so on).
After editing a file in `/etc/joyous`, restart that service.

**Nixplay:** set `keychain_account` in `/etc/joyous/nixplay-config.yaml` to your
Nixplay email, and put the password in `/etc/joyous/nixplay-password`
(`sudo install -m 600 /dev/stdin /etc/joyous/nixplay-password`, type it, then
Ctrl-D). systemd hands it to the service; nothing else can read it.

**reMarkable:** the bridge copies over SSH as the `joyous` user. Put a key in
`/var/lib/joyous/.ssh/` (owned by `joyous`) and its public half on the tablet.

**Bluetooth** (InkJoy frame setup) needs BlueZ; the `joyous` user is added to
the `bluetooth` group.

Upgrading (`sudo apt install ./joyous_X_arch.deb`) keeps your settings and
restarts the running services. Removing keeps `/var/lib/joyous`.
