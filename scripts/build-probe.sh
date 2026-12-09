#!/usr/bin/env bash

# Configure the PS5 linker on Linux.
PROJECT_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
mkdir -p "$PROJECT_ROOT/toolchain/llvm/bin"
rm -f "$PROJECT_ROOT/toolchain/llvm/bin/prospero-lld"
printf "%s
" "#!/bin/sh" "exec ld.lld "\$@"" > "$PROJECT_ROOT/toolchain/llvm/bin/prospero-lld"
chmod +x "$PROJECT_ROOT/toolchain/llvm/bin/prospero-lld"
export PATH="$PROJECT_ROOT/toolchain/llvm/bin:$PATH"

# Minimal PS5 Go proof-of-life. This is NOT a NetBird client yet.
set -euo pipefail
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
SDK="$ROOT/toolchain/ps5-payload-sdk"
GOROOT_PS5="$ROOT/goroot"
UPSTREAM="$ROOT/upstream/ps5-tailscale"
OUT="$ROOT/out"
[[ -f "$SDK/target/include/ps5/kernel.h" ]] || { echo "PS5 SDK missing: $SDK" >&2; exit 1; }
[[ -x "$GOROOT_PS5/bin/go" ]] || { echo "Patched Go missing: $GOROOT_PS5" >&2; exit 1; }
[[ -f "$UPSTREAM/launcher/main.c" ]] || { echo "Submodule missing: git submodule update --init" >&2; exit 1; }
command -v clang >/dev/null
mkdir -p "$OUT" "$ROOT/.gocache" "$ROOT/.gotmp"
echo "Building Go PIE..."
(cd "$ROOT/cmd/probe" && env GOROOT="$GOROOT_PS5" GOOS=freebsd GOARCH=amd64 CGO_ENABLED=0 GOTOOLCHAIN=local GOCACHE="$ROOT/.gocache" GOTMPDIR="$ROOT/.gotmp" "$GOROOT_PS5/bin/go" build -buildmode=pie -trimpath -ldflags="-s -w" -o "$OUT/netbird-probe.bin" .)
echo "Building PS5 ELF..."
env SCE_PROSPERO_SDK_DIR="$SDK" clang --start-no-unused-arguments \
  -target x86_64-sie-ps5 -fvisibility-nodllstorageclass=default \
  -isysroot "$SDK" -isystem "$SDK/target/include" -L "$SDK/target/lib" \
  -fno-stack-protector -fno-plt -femulated-tls -lc --end-no-unused-arguments \
  -O2 -Wall "-DGO_IMAGE=\"$OUT/netbird-probe.bin\"" \
  '-DPROCESS_NAME="netbird-probe.elf"' \
  -DGOLOAD_DEBUG -DGOLOAD_WATCHDOG=30 \
  -o "$OUT/netbird-probe.elf" \
  "$UPSTREAM/launcher/main.c" "$UPSTREAM/launcher/goload.c" \
  "$UPSTREAM/launcher/homeicon.c" "$UPSTREAM/launcher/report.c" \
  --start-no-unused-arguments --sysroot "$SDK" '-Wl,--hash-style=gnu' \
  -lkernel_web -lSceLibcInternal -lSceNet --end-no-unused-arguments
echo "Built: $OUT/netbird-probe.elf"
file "$OUT/netbird-probe.elf"
