#!/usr/bin/env bash
set -euo pipefail
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
TEMP="$(mktemp -d)"
trap 'rm -rf "$TEMP"' EXIT
cc -O2 -Wall -Wextra -Werror -o "$TEMP/test-lock" "$ROOT/launcher/netbird/instance_lock.c" "$ROOT/launcher/netbird/instance_lock_test.c"
"$TEMP/test-lock" "$TEMP/netbird.lock"
