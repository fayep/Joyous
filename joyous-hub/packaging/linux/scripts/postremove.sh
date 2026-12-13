#!/bin/sh
set -e
if command -v systemctl >/dev/null && [ -d /run/systemd/system ]; then
	systemctl daemon-reload || true
fi
# The photo library in /var/lib/joyous and the joyous user are kept, even on
# purge: remove them by hand if you really want them gone.
