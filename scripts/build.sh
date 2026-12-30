#!/usr/bin/env bash
# Build the wav2mp3 Schwung module for the Ableton Move (ARM64).
#
# Run from the repository root (or anywhere). On Linux/macOS this uses local
# Docker; from Git Bash on Windows it uses Docker in WSL. The result is
# dist/wav2mp3/ and dist/wav2mp3-module.tar.gz.
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/.." && pwd)"
IMAGE="schwung-wav2mp3-builder"

if [ "${WAV2MP3_IN_DOCKER:-0}" != "1" ]; then
    cd "$REPO_ROOT"
    . "$SCRIPT_DIR/docker.sh"

    if ! run_docker image inspect "$IMAGE" >/dev/null 2>&1; then
        echo "Building build image $IMAGE (first time only)..."
        run_docker build -t "$IMAGE" "$DOCKER_REPO/scripts"
    fi

    echo "Running cross-build in $IMAGE..."
    run_docker run --rm \
        -e WAV2MP3_IN_DOCKER=1 \
        -e HOME=/tmp \
        -v "$DOCKER_REPO:/work" \
        -w /work \
        ${USER_ARGS[@]+"${USER_ARGS[@]}"} \
        "$IMAGE" \
        bash ./scripts/build.sh
    exit 0
fi

# ---- inside the build container ----
CROSS_PREFIX="${CROSS_PREFIX:-aarch64-linux-gnu-}"
CC_BIN="${CROSS_PREFIX}gcc"

cd "$REPO_ROOT"
mkdir -p build

SHINE_DIR="third_party/shine/src/lib"
if [ ! -f "$SHINE_DIR/shine.h" ]; then
    echo "Error: vendored shine sources not found at $SHINE_DIR" >&2
    exit 1
fi

echo "Compiling mp3enc (static ARM64)..."
SHINE_SRCS=()
for f in "$SHINE_DIR"/*.c; do SHINE_SRCS+=("$f"); done
"$CC_BIN" -O2 -fsigned-char -funroll-loops -Wall -Wextra \
    -I "$SHINE_DIR" \
    src/mp3enc.c "${SHINE_SRCS[@]}" \
    -lm -static -o build/mp3enc

echo "Compiling mp3d (GOOS=linux GOARCH=arm64, CGO_ENABLED=0)..."
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 \
    go build -buildvcs=false -trimpath -ldflags "-s -w" -o build/mp3d ./cmd/mp3d

echo "Packaging module..."
rm -rf dist/wav2mp3
mkdir -p dist/wav2mp3/third_party/shine
cp module.json ui.js help.json service.sh dist/wav2mp3/
cp build/mp3d build/mp3enc dist/wav2mp3/
cp third_party/shine/LICENSE third_party/shine/NOTICE dist/wav2mp3/third_party/shine/
if [ -f third_party/shine/README.md ]; then
    cp third_party/shine/README.md dist/wav2mp3/third_party/shine/
fi
chmod +x dist/wav2mp3/service.sh dist/wav2mp3/mp3d dist/wav2mp3/mp3enc
chmod 644 dist/wav2mp3/module.json dist/wav2mp3/ui.js dist/wav2mp3/help.json

tar -czf dist/wav2mp3-module.tar.gz -C dist wav2mp3

echo "Built:"
echo "  dist/wav2mp3/"
echo "  dist/wav2mp3-module.tar.gz"
