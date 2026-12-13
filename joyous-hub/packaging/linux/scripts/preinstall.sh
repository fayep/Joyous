#!/bin/sh
set -e
# The joyous system user owns /var/lib/joyous and runs every service.
if ! getent group joyous >/dev/null; then
	groupadd --system joyous
fi
if ! getent passwd joyous >/dev/null; then
	useradd --system --gid joyous --home-dir /var/lib/joyous --no-create-home \
		--shell /usr/sbin/nologin --comment "Joyous photo frames" joyous
fi
if getent group bluetooth >/dev/null; then
	usermod -a -G bluetooth joyous || true
fi
