#!/usr/bin/env bash
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
SDK="$ROOT/toolchain/ps5-payload-sdk"
GOROOT_PS5="$ROOT/goroot"
OUT="$ROOT/out"
LINKER_DIR="$ROOT/toolchain/llvm/bin"
LAUNCHER="$ROOT/launcher/netbird"

[[ -f "$SDK/target/include/ps5/kernel.h" ]] || { echo "PS5 SDK missing: $SDK" >&2; exit 1; }
[[ -x "$GOROOT_PS5/bin/go" ]] || { echo "Patched Go missing: $GOROOT_PS5" >&2; exit 1; }
[[ -f "$ROOT/upstream/netbird/client/embed/embed.go" ]] || { echo 'NetBird submodule missing: git submodule update --init upstream/netbird' >&2; exit 1; }
command -v clang >/dev/null || { echo 'clang is required' >&2; exit 1; }
command -v ld.lld >/dev/null || { echo 'ld.lld is required' >&2; exit 1; }
command -v file >/dev/null || { echo 'file is required' >&2; exit 1; }
mkdir -p "$LINKER_DIR" "$OUT" "$ROOT/.gocache" "$ROOT/.gotmp"
printf '%s\n' '#!/bin/sh' 'exec ld.lld "$@"' > "$LINKER_DIR/prospero-lld"
chmod +x "$LINKER_DIR/prospero-lld"
export PATH="$LINKER_DIR:$PATH"

"$ROOT/scripts/prepare-wgctrl.sh"
"$ROOT/scripts/prepare-wireguard.sh"
"$ROOT/scripts/prepare-netbird.sh"
echo 'Building NetBird Go PIE...'
(cd "$ROOT/cmd/netbird-ps5" && env GOROOT="$GOROOT_PS5" GOOS=freebsd GOARCH=amd64 CGO_ENABLED=0 GOTOOLCHAIN=local GOCACHE="$ROOT/.gocache" GOTMPDIR="$ROOT/.gotmp" "$GOROOT_PS5/bin/go" build -tags ps5 -buildmode=pie -trimpath -ldflags='-s -w' -o "$OUT/netbird-ps5.bin" .)
echo 'Building PS5 ELF...'
env SCE_PROSPERO_SDK_DIR="$SDK" clang --start-no-unused-arguments \
  -target x86_64-sie-ps5 -fvisibility-nodllstorageclass=default \
  -isysroot "$SDK" -isystem "$SDK/target/include" -L "$SDK/target/lib" \
  -fno-stack-protector -fno-plt -femulated-tls -lc --end-no-unused-arguments \
  -O2 -Wall "-DGO_IMAGE=\"$OUT/netbird-ps5.bin\"" \
  '-DPROCESS_NAME="netbird-ps5.elf"' \
  -DGOLOAD_DEBUG -DGOLOAD_WATCHDOG=240 \
  -o "$OUT/netbird-ps5.elf" \
  "$LAUNCHER/main.c" "$LAUNCHER/goload.c" "$LAUNCHER/report.c" "$LAUNCHER/notify.c" "$LAUNCHER/instance_lock.c" \
  --start-no-unused-arguments --sysroot "$SDK" '-Wl,--hash-style=gnu' \
  -lkernel_web -lSceLibcInternal -lSceNet --end-no-unused-arguments
echo "Built: $OUT/netbird-ps5.elf"
file "$OUT/netbird-ps5.elf"
