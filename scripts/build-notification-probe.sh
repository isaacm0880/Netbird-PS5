#!/usr/bin/env bash
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
SDK="$ROOT/toolchain/ps5-payload-sdk"
OUT="$ROOT/out"
LINKER_DIR="$ROOT/toolchain/llvm/bin"
[[ -f "$SDK/target/include/ps5/kernel.h" ]] || { echo "PS5 SDK missing" >&2; exit 1; }
mkdir -p "$OUT" "$LINKER_DIR"
printf '%s\n' '#!/bin/sh' 'exec ld.lld "$@"' > "$LINKER_DIR/prospero-lld"
chmod +x "$LINKER_DIR/prospero-lld"
export PATH="$LINKER_DIR:$PATH"
env SCE_PROSPERO_SDK_DIR="$SDK" clang --start-no-unused-arguments \
  -target x86_64-sie-ps5 -fvisibility-nodllstorageclass=default \
  -isysroot "$SDK" -isystem "$SDK/target/include" -L "$SDK/target/lib" \
  -fno-stack-protector -fno-plt -femulated-tls -lc --end-no-unused-arguments \
  -O2 -Wall -o "$OUT/netbird-notification-probe.elf" \
  "$ROOT/launcher/notification_probe/main.c" \
  --start-no-unused-arguments --sysroot "$SDK" '-Wl,--hash-style=gnu' \
  -lkernel_web -lSceLibcInternal -lSceNet --end-no-unused-arguments
file "$OUT/netbird-notification-probe.elf"
