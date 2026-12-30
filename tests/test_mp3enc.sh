#!/usr/bin/env bash
# Host-side test for mp3enc: compiles it natively against the vendored shine
# sources, then generates WAVs and verifies the encoded MP3s and error cases.
# Requires a host C compiler (gcc by default) and python3.
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/.." && pwd)"
cd "$REPO_ROOT"

CC="${CC:-gcc}"
if ! command -v "$CC" >/dev/null 2>&1; then
    echo "Error: C compiler '$CC' not found (set CC=...)." >&2
    exit 1
fi
if ! command -v python3 >/dev/null 2>&1; then
    echo "Error: python3 not found." >&2
    exit 1
fi

SHINE_DIR="third_party/shine/src/lib"
mkdir -p build tests/tmp

echo "Building host mp3enc..."
"$CC" -O2 -fsigned-char -funroll-loops -Wall -Wextra \
    -I "$SHINE_DIR" \
    src/mp3enc.c "$SHINE_DIR"/*.c \
    -lm -o build/mp3enc-host

echo "Running mp3enc tests..."
python3 tests/mp3enc_test.py build/mp3enc-host tests/tmp
