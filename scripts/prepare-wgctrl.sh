#!/usr/bin/env bash
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
GOROOT_PS5="$ROOT/goroot"
DEST="$ROOT/toolchain/wgctrl"
VERSION='v0.0.0-20241231184526-a9ab2273dd10'
[[ -x "$GOROOT_PS5/bin/go" ]] || { echo "Patched Go missing: $GOROOT_PS5" >&2; exit 1; }
command -v patch >/dev/null || { echo 'patch is required' >&2; exit 1; }
command -v python3 >/dev/null || { echo 'python3 is required' >&2; exit 1; }
command -v sha256sum >/dev/null || { echo 'sha256sum is required' >&2; exit 1; }
PATCH_ID="$VERSION $(sha256sum "$ROOT/patches/wgctrl-ps5.patch")"
if [[ -f "$DEST/os_freebsd_ps5.go" && -f "$DEST/.ps5-patch-id" ]] && [[ "$(cat "$DEST/.ps5-patch-id")" == "$PATCH_ID" ]]; then
  echo "PS5 wgctrl patch already prepared from $VERSION"
  exit 0
fi
MODULE_JSON="$(env GOROOT="$GOROOT_PS5" GOTOOLCHAIN=local "$GOROOT_PS5/bin/go" mod download -json "golang.zx2c4.com/wireguard/wgctrl@$VERSION")"
MODULE_DIR="$(python3 -c 'import json,sys; print(json.load(sys.stdin)["Dir"])' <<< "$MODULE_JSON")"
[[ -f "$MODULE_DIR/LICENSE.md" ]] || { echo 'wgctrl download is incomplete' >&2; exit 1; }
mkdir -p "$ROOT/toolchain"
rm -rf "$DEST"
cp -a "$MODULE_DIR" "$DEST"
chmod -R u+w "$DEST"
patch -s -d "$DEST" -p1 < "$ROOT/patches/wgctrl-ps5.patch"
printf '%s\n' "$PATCH_ID" > "$DEST/.ps5-patch-id"
echo "Prepared PS5 wgctrl patch from $VERSION"
