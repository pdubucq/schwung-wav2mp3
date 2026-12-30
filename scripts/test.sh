#!/usr/bin/env bash
# Runs the host-side tests (x86-64) in Docker:
#   go vet ./... && go test ./...
#       mp3d: path validation, busy 409, state.json transitions, SIGTERM cleanup,
#       idle exit
#   bash tests/test_mp3enc.sh
#       mp3enc: real encodes (44.1/48/32 kHz, stereo/mono) and rejected inputs
#
# On Windows Git Bash this uses Docker in WSL (see scripts/docker.sh).
# Usage:  ./scripts/test.sh
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/.." && pwd)"
IMAGE="schwung-wav2mp3-builder"

if [ "${WAV2MP3_IN_DOCKER:-0}" != "1" ]; then
    cd "$REPO_ROOT"
    . "$SCRIPT_DIR/docker.sh"

    if ! run_docker image inspect "$IMAGE" >/dev/null 2>&1; then
        echo "Building test/build image $IMAGE (first time only)..."
        run_docker build -t "$IMAGE" "$DOCKER_REPO/scripts"
    fi

    echo "Running host tests in $IMAGE..."
    run_docker run --rm \
        -e WAV2MP3_IN_DOCKER=1 \
        -e HOME=/tmp \
        -e GOCACHE=/tmp/gocache \
        -v "$DOCKER_REPO:/work" \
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
