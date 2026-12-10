#!/usr/bin/env bash
set -euo pipefail
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
VERSION='v0.0.0-20261021152105-0de46b309cdb'
PATCH="$ROOT/patches/wireguard-netstack-ps5.patch"
DEST="$ROOT/toolchain/wireguard-go"
SOURCE="$(cd "$ROOT/cmd/netbird-ps5" && go mod download -json "github.com/netbirdio/wireguard-go@$VERSION" | python3 -c 'import json,sys; print(json.load(sys.stdin)["Dir"])')"
PATCH_ID="$VERSION $(sha256sum "$PATCH")"
if [[ -f "$DEST/.ps5-patch-id" ]] && [[ "$(cat "$DEST/.ps5-patch-id")" == "$PATCH_ID" ]]; then
  echo 'PS5 WireGuard netstack patch already prepared'
  exit 0
fi
python3 - "$SOURCE" "$DEST" <<'PY'
from pathlib import Path
import shutil, stat, sys
src,dst=map(Path,sys.argv[1:])
if dst.exists():
    dst.chmod(dst.stat().st_mode | stat.S_IWUSR)
    for path in dst.rglob('*'):
        path.chmod(path.stat().st_mode | stat.S_IWUSR)
    shutil.rmtree(dst)
shutil.copytree(src,dst)
dst.chmod(dst.stat().st_mode | stat.S_IWUSR)
for path in dst.rglob('*'):
    path.chmod(path.stat().st_mode | stat.S_IWUSR)
PY
patch -s -d "$DEST" -p1 < "$PATCH"
printf '%s\n' "$PATCH_ID" > "$DEST/.ps5-patch-id"
echo "Prepared PS5 WireGuard netstack patch from $VERSION"
