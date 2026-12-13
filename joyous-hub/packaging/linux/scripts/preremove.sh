#!/bin/sh
set -e
# Stop and disable on removal (not on upgrade).
case "$1" in
remove | 0) ;;
*) exit 0 ;;
esac
command -v systemctl >/dev/null || exit 0
[ -d /run/systemd/system ] || exit 0
for s in joyous-remarkable-bridge joyous-nixplay-bridge joyous-samsung-bridge joyous-inkjoy-bridge joyous-hub; do
	systemctl disable --now "$s.service" 2>/dev/null || true
done
