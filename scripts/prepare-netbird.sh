#!/usr/bin/env bash
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
SOURCE="$ROOT/upstream/netbird"
DEST="$ROOT/toolchain/netbird"
PATCH="$ROOT/patches/netbird-ps5.patch"
[[ -f "$SOURCE/client/system/info_freebsd.go" ]] || { echo 'NetBird submodule missing' >&2; exit 1; }
SOURCE_ID="$(git -C "$SOURCE" rev-parse HEAD)"
[[ "$SOURCE_ID" == '1e9708730eea7265691ff62f0bf6545da62db3f1' ]] || { echo "Unexpected NetBird source: $SOURCE_ID" >&2; exit 1; }
PATCH_ID="$SOURCE_ID $(sha256sum "$PATCH")"
if [[ -f "$DEST/.ps5-patch-id" ]] && [[ "$(cat "$DEST/.ps5-patch-id")" == "$PATCH_ID" ]]; then
  echo 'PS5 NetBird patch already prepared'
  exit 0
fi
rm -rf "$DEST"
cp -a "$SOURCE" "$DEST"
chmod -R u+w "$DEST"
patch -s -d "$DEST" -p1 < "$PATCH"
printf '%s\n' "$PATCH_ID" > "$DEST/.ps5-patch-id"
echo "Prepared PS5 NetBird patch from $SOURCE_ID"
