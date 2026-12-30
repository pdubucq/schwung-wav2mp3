# Cross-build environment for the wav2mp3 module (target: Ableton Move, aarch64).
FROM golang:1.26-bookworm

RUN apt-get update && apt-get install -y --no-install-recommends \
        gcc-aarch64-linux-gnu \
        libc6-dev-arm64-cross \
        file \
    && rm -rf /var/lib/apt/lists/*

WORKDIR /work
