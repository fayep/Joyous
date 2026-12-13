#!/usr/bin/env bash
# Build the Joyous .deb from already-built Linux binaries with nfpm.
# Usage: package-deb.sh <bin-dir> <version> <goarch> <out-dir>
set -euo pipefail
BIN_DIR="$(cd "${1:?bin dir}" && pwd)"
VERSION="${2:?version}"
GOARCH_T="${3:?goarch}"
OUT_DIR="${4:?out dir}"
SRC_DIR="$(cd "$(dirname "$0")/.." && pwd)"
NFPM="${NFPM:-nfpm}"
mkdir -p "$OUT_DIR"
OUT_DIR="$(cd "$OUT_DIR" && pwd)"

v="${VERSION#v}"
[[ "$v" =~ ^[0-9] ]] || v="0.0.0~${v//[^A-Za-z0-9.]/.}" # dev builds sort before releases
cd "$SRC_DIR"
# nfpm doesn't expand variables in file paths, so fill the template here.
cfg="$(mktemp)"
trap 'rm -f "$cfg"' EXIT
sed -e "s|\${BIN_DIR}|$BIN_DIR|g" -e "s|\${DEB_VERSION}|$v|g" -e "s|\${DEB_ARCH}|$GOARCH_T|g" \
	packaging/linux/nfpm.yaml >"$cfg"
"$NFPM" package --config "$cfg" --packager deb --target "$OUT_DIR/"
ls "$OUT_DIR"/*.deb
