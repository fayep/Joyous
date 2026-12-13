#!/bin/sh
set -e
install -d -o joyous -g joyous -m 0750 /var/lib/joyous
chgrp joyous /etc/joyous/*.yaml && chmod 0640 /etc/joyous/*.yaml
command -v systemctl >/dev/null || exit 0
[ -d /run/systemd/system ] || exit 0
systemctl daemon-reload
# The hub is the core service: make sure it is enabled and running, on a
# first install and also when reinstalling after a removal (which disabled
# it). Then restart whatever was already running, so an upgrade picks up
# the new binaries.
systemctl enable --now joyous-hub.service || true
for s in joyous-hub joyous-inkjoy-bridge joyous-samsung-bridge joyous-nixplay-bridge joyous-remarkable-bridge; do
	systemctl try-restart "$s.service" || true
done
