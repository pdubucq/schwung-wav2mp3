#!/usr/bin/env bash
# Build the wav2mp3 Schwung module for the Ableton Move (ARM64).
#
# Run this from the repository root (or anywhere). Outside Docker it launches
# the build container, then runs itself inside. From Git Bash on Windows it
# falls back to `wsl docker`. Output: dist/wav2mp3/ and
# dist/wav2mp3-module.tar.gz.
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/.." && pwd)"
IMAGE="schwung-wav2mp3-builder"

if [ "${WAV2MP3_IN_DOCKER:-0}" != "1" ]; then
    DOCKER=""
    if command -v docker >/dev/null 2>&1; then
        DOCKER="docker"
    elif command -v wsl >/dev/null 2>&1; then
        DOCKER="wsl docker"
    else
        echo "Error: docker not found (or WSL with Docker, from Git Bash)." >&2
        exit 1
    fi

    case "$(uname -s)" in
        MINGW*|MSYS*|CYGWIN*)
            HOST_REPO="$(pwd -W)"
            if [ "$DOCKER" = "wsl docker" ]; then
                HOST_REPO="$(wsl wslpath -a -u "$HOST_REPO")"
            fi
            USER_ARGS=()
            ;;
        *)
            HOST_REPO="$REPO_ROOT"
            USER_ARGS=(-u "$(id -u):$(id -g)")
            ;;
    esac

    if ! $DOCKER image inspect "$IMAGE" >/dev/null 2>&1; then
        echo "Building build image $IMAGE (first time only)..."
        $DOCKER build -t "$IMAGE" -f "$SCRIPT_DIR/Dockerfile" "$SCRIPT_DIR"
    fi

    echo "Running cross-build in $IMAGE..."
    $DOCKER run --rm \
        -e WAV2MP3_IN_DOCKER=1 \
        -e HOME=/tmp \
        -v "$HOST_REPO:/work" \
        -w /work \
        ${USER_ARGS[@]+"${USER_ARGS[@]}"} \
        "$IMAGE" \
        ./scripts/build.sh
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
