#!/usr/bin/env bash
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
SDK="$ROOT/toolchain/ps5-payload-sdk"
GOROOT_PS5="$ROOT/goroot"
UPSTREAM="$ROOT/upstream/ps5-tailscale"
OUT="$ROOT/out"
LINKER_DIR="$ROOT/toolchain/llvm/bin"

[[ -f "$SDK/target/include/ps5/kernel.h" ]] || { echo "PS5 SDK missing: $SDK" >&2; exit 1; }
[[ -x "$GOROOT_PS5/bin/go" ]] || { echo "Patched Go missing: $GOROOT_PS5" >&2; exit 1; }
[[ -f "$UPSTREAM/launcher/main.c" ]] || { echo "Submodule missing: git submodule update --init upstream/ps5-tailscale" >&2; exit 1; }
command -v clang >/dev/null || { echo 'clang is required' >&2; exit 1; }
command -v ld.lld >/dev/null || { echo 'ld.lld is required' >&2; exit 1; }
command -v file >/dev/null || { echo 'file is required' >&2; exit 1; }

# Clang's PS5 target invokes prospero-lld. Keep the compatibility wrapper local
# to this checkout and recreate it on every build; never modify system LLVM.
mkdir -p "$LINKER_DIR" "$OUT" "$ROOT/.gocache" "$ROOT/.gotmp"
printf '%s\n' '#!/bin/sh' 'exec ld.lld "$@"' > "$LINKER_DIR/prospero-lld"
chmod +x "$LINKER_DIR/prospero-lld"
export PATH="$LINKER_DIR:$PATH"

echo 'Building Go PIE...'
(cd "$ROOT/cmd/probe" && env GOROOT="$GOROOT_PS5" GOOS=freebsd GOARCH=amd64 CGO_ENABLED=0 GOTOOLCHAIN=local GOCACHE="$ROOT/.gocache" GOTMPDIR="$ROOT/.gotmp" "$GOROOT_PS5/bin/go" build -buildmode=pie -trimpath -ldflags='-s -w' -o "$OUT/netbird-probe.bin" .)
echo 'Building PS5 ELF...'
env SCE_PROSPERO_SDK_DIR="$SDK" clang --start-no-unused-arguments \
  -target x86_64-sie-ps5 -fvisibility-nodllstorageclass=default \
  -isysroot "$SDK" -isystem "$SDK/target/include" -L "$SDK/target/lib" \
  -fno-stack-protector -fno-plt -femulated-tls -lc --end-no-unused-arguments \
  -O2 -Wall "-DGO_IMAGE=\"$OUT/netbird-probe.bin\"" \
  '-DPROCESS_NAME="netbird-probe.elf"' \
  -DGOLOAD_DEBUG -DGOLOAD_WATCHDOG=120 \
  -o "$OUT/netbird-probe.elf" \
  "$UPSTREAM/launcher/main.c" "$UPSTREAM/launcher/goload.c" \
  "$UPSTREAM/launcher/homeicon.c" "$UPSTREAM/launcher/report.c" \
  --start-no-unused-arguments --sysroot "$SDK" '-Wl,--hash-style=gnu' \
  -lkernel_web -lSceLibcInternal -lSceNet --end-no-unused-arguments
echo "Built: $OUT/netbird-probe.elf"
file "$OUT/netbird-probe.elf"
