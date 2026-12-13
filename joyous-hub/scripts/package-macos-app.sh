#!/usr/bin/env bash
# Build Joyous.app (menu-bar app + hub and bridges as bundled launchd agents)
# and a DMG from already-built Go binaries.
#
# Usage: package-macos-app.sh <bin-dir> <version> <out-dir>
#
# Signing (all optional; without them the app is ad-hoc signed and the first
# launch needs right-click → Open):
#   SIGN_IDENTITY        "Developer ID Application: Name (TEAMID)"
#   NOTARY_APPLE_ID      Apple ID email          } all three to notarise
#   NOTARY_PASSWORD      app-specific password    }
#   NOTARY_TEAM_ID       team ID                  }
set -euo pipefail

BIN_DIR="$(cd "${1:?bin dir}" && pwd)"
VERSION="${2:?version}"
OUT_DIR="${3:?out dir}"
SRC_DIR="$(cd "$(dirname "$0")/.." && pwd)"
SIGN_IDENTITY="${SIGN_IDENTITY:--}"
mkdir -p "$OUT_DIR"
OUT_DIR="$(cd "$OUT_DIR" && pwd)"

work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT
app="$work/Joyous.app"
mkdir -p "$app/Contents/MacOS" "$app/Contents/Library/LaunchAgents" "$app/Contents/Resources"

short="${VERSION#v}"
[[ "$short" =~ ^[0-9]+(\.[0-9]+)*$ ]] || short="0.0.0" # dev builds
sed -e "s/__VERSION__/$short/" -e "s/__BUILD__/${GITHUB_RUN_NUMBER:-$(date +%Y%m%d%H%M)}/" \
	"$SRC_DIR/macos/Joyous/Info.plist" >"$app/Contents/Info.plist"
plutil -lint "$app/Contents/Info.plist" >/dev/null

echo "==> Joyous.app: menu-bar app"
xcrun swiftc -O -target arm64-apple-macos13 \
	"$SRC_DIR/macos/Joyous/main.swift" -o "$app/Contents/MacOS/Joyous" 2>&1 |
	grep -v '^$' || true
[[ -x "$app/Contents/MacOS/Joyous" ]]

for bin in joyous-hub inkjoy-bridge samsung-bridge nixplay-bridge remarkable-bridge; do
	cp "$BIN_DIR/$bin" "$app/Contents/MacOS/$bin"
done
cp "$SRC_DIR"/macos/LaunchAgents/*.plist "$app/Contents/Library/LaunchAgents/"
cp "$SRC_DIR/LICENSE" "$SRC_DIR/THIRD_PARTY_NOTICES.md" "$SRC_DIR"/*.yaml.example "$app/Contents/Resources/"

sign() { # path [entitlements]
	local args=(--force --sign "$SIGN_IDENTITY")
	if [[ "$SIGN_IDENTITY" != "-" ]]; then
		args+=(--options runtime --timestamp)
	fi
	[[ -n "${2:-}" ]] && args+=(--entitlements "$2")
	codesign "${args[@]}" "$1"
}
echo "==> signing ($([[ "$SIGN_IDENTITY" == "-" ]] && echo ad-hoc || echo "$SIGN_IDENTITY"))"
for bin in joyous-hub samsung-bridge nixplay-bridge remarkable-bridge; do
	sign "$app/Contents/MacOS/$bin" "$SRC_DIR/entitlements.plist"
done
sign "$app/Contents/MacOS/inkjoy-bridge" "$SRC_DIR/entitlements-inkjoy.plist"
sign "$app" "$SRC_DIR/entitlements.plist"
codesign --verify --strict --deep "$app"

notarize() { # path
	[[ -n "${NOTARY_APPLE_ID:-}" && -n "${NOTARY_PASSWORD:-}" && -n "${NOTARY_TEAM_ID:-}" && "$SIGN_IDENTITY" != "-" ]] || return 0
	echo "==> notarising $(basename "$1")"
	xcrun notarytool submit "$1" --apple-id "$NOTARY_APPLE_ID" --password "$NOTARY_PASSWORD" \
		--team-id "$NOTARY_TEAM_ID" --wait
}

# Notarise the app (as a zip), staple it, then build, sign, notarise and
# staple the DMG that carries it.
if [[ -n "${NOTARY_APPLE_ID:-}" && "$SIGN_IDENTITY" != "-" ]]; then
	ditto -c -k --keepParent "$app" "$work/Joyous.zip"
	notarize "$work/Joyous.zip"
	xcrun stapler staple "$app"
fi

dmgroot="$work/dmg"
mkdir -p "$dmgroot"
cp -R "$app" "$dmgroot/"
ln -s /Applications "$dmgroot/Applications"
dmg="$OUT_DIR/Joyous-${VERSION}-macos-arm64.dmg"
rm -f "$dmg"
hdiutil create -quiet -volname "Joyous" -srcfolder "$dmgroot" -fs HFS+ -format UDZO "$dmg"
if [[ "$SIGN_IDENTITY" != "-" ]]; then
	codesign --force --sign "$SIGN_IDENTITY" --timestamp "$dmg"
	if [[ -n "${NOTARY_APPLE_ID:-}" ]]; then
		notarize "$dmg"
		xcrun stapler staple "$dmg"
	fi
fi
echo "==> $dmg"
