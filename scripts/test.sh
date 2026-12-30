#!/usr/bin/env bash
# Runs the host-side tests (x86-64) in Docker:
#   go vet ./... && go test ./...
#       mp3d: path validation, busy 409, state.json transitions, SIGTERM cleanup,
#       idle exit
#   bash tests/test_mp3enc.sh
#       mp3enc: real encodes (44.1/48/32 kHz, stereo/mono) and rejected inputs
#
# Usage:  ./scripts/test.sh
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
        echo "Building test/build image $IMAGE (first time only)..."
        $DOCKER build -t "$IMAGE" -f "$SCRIPT_DIR/Dockerfile" "$SCRIPT_DIR"
    fi

    echo "Running host tests in $IMAGE..."
    $DOCKER run --rm \
        -e WAV2MP3_IN_DOCKER=1 \
        -e HOME=/tmp \
        -e GOCACHE=/tmp/gocache \
        -v "$HOST_REPO:/work" \
        -w /work \
        ${USER_ARGS[@]+"${USER_ARGS[@]}"} \
        "$IMAGE" \
        bash ./scripts/test.sh
    exit 0
fi

cd "$REPO_ROOT"

echo "=== go vet + go test ==="
go vet ./...
go test ./... -count=1

echo "=== mp3enc host tests ==="
bash tests/test_mp3enc.sh
