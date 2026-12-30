#!/usr/bin/env python3
"""Host-side tests for mp3enc.

Generates WAV inputs and malformed variants, runs the encoder, and verifies
the MP3 stream without external tools by parsing every MPEG frame (bitrate,
sample rate, channel mode, duration) and checking for the gapless Info frame.
"""

import math
import os
import struct
import subprocess
import sys

RATE_TABLE = {
    3: [44100, 48000, 32000],  # MPEG-1
    2: [22050, 24000, 16000],  # MPEG-2
    0: [11025, 12000, 8000],   # MPEG-2.5
}
BITRATE_TABLE = {
    3: [None, 32, 40, 48, 56, 64, 80, 96, 112, 128, 160, 192, 224, 256, 320, None],
    2: [None, 8, 16, 24, 32, 40, 48, 56, 64, 80, 96, 112, 128, 144, 160, None],
    0: [None, 8, 16, 24, 32, 40, 48, 56, 64, 80, 96, 112, 128, 144, 160, None],
}
SAMPLES_PER_FRAME = {3: 1152, 2: 576, 0: 576}
VERSION_NAME = {3: 1, 2: 2, 0: 2.5}


def parse_mp3(data):
    pos = 0
    if data.startswith(b"ID3"):
        if len(data) < 10:
            raise AssertionError("truncated ID3 tag")
        size = (((data[6] & 0x7F) << 21) | ((data[7] & 0x7F) << 14) |
                ((data[8] & 0x7F) << 7) | (data[9] & 0x7F))
        pos = 10 + size

    frames = []
    while pos + 4 <= len(data):
        b0, b1, b2, b3 = data[pos:pos + 4]
        if b0 != 0xFF or (b1 & 0xE0) != 0xE0:
            raise AssertionError(
                "lost frame sync at byte %d: %02x %02x %02x %02x" %
                (pos, b0, b1, b2, b3))
        version_bits = (b1 >> 3) & 0x03
        layer_bits = (b1 >> 1) & 0x03
        if version_bits not in RATE_TABLE or layer_bits != 0x01:
            raise AssertionError("unsupported frame header at byte %d" % pos)
        bitrate_idx = (b2 >> 4) & 0x0F
        rate_idx = (b2 >> 2) & 0x03
        padding = (b2 >> 1) & 0x01
        channel_mode = (b3 >> 6) & 0x03

        bitrate_kbps = BITRATE_TABLE[version_bits][bitrate_idx]
        if bitrate_kbps is None:
            raise AssertionError("invalid bitrate index %d at %d" %
                                 (bitrate_idx, pos))
        if rate_idx == 3:
            raise AssertionError("invalid samplerate index at %d" % pos)
        rate = RATE_TABLE[version_bits][rate_idx]

        if version_bits == 3:
            frame_len = 144 * bitrate_kbps * 1000 // rate + padding
        else:
            frame_len = 72 * bitrate_kbps * 1000 // rate + padding

        if frame_len <= 4 or pos + frame_len > len(data):
            raise AssertionError("bad frame length %d at byte %d" %
                                 (frame_len, pos))

        frames.append({
            "version": VERSION_NAME[version_bits],
            "bitrate": bitrate_kbps * 1000,
            "rate": rate,
            "mode": channel_mode,
            "samples": SAMPLES_PER_FRAME[version_bits],
            "excerpt": data[pos:pos + frame_len],
        })
        pos += frame_len

    if pos != len(data):
        raise AssertionError("trailing %d bytes" % (len(data) - pos))
    if not frames:
        raise AssertionError("no frames")
    return frames


def pcm_sine(rate, channels, seconds, freq=440.0, amp=0.4):
    frames = int(rate * seconds)
    out = bytearray()
    for i in range(frames):
        v = int(amp * 32767 * math.sin(2.0 * math.pi * freq * i / rate))
        for c in range(channels):
            out += struct.pack("<h", v if c == 0 else -v)
    return frames, bytes(out)


def make_wav_bytes(rate=44100, channels=1, bits=16, seconds=0.5, data=None,
                   format_tag=1):
    if data is None:
        _, data = pcm_sine(rate, channels, seconds)
    block = channels * (bits // 8)
    byte_rate = rate * block
    fmt = struct.pack("<HHIIHH", format_tag, channels, rate, byte_rate,
                      block, bits)
    chunks = b"fmt " + struct.pack("<I", len(fmt)) + fmt
    chunks += b"data" + struct.pack("<I", len(data)) + data
    if len(data) % 2:
        chunks += b"\x00"
    body = b"WAVE" + chunks
    return b"RIFF" + struct.pack("<I", len(body)) + body


def run_encode(bin_path, wav_path, out_path, kbps="192"):
    return subprocess.run([bin_path, wav_path, out_path, kbps],
                          capture_output=True, text=True)


def check_encode(bin_path, tmp, name, rate, channels, seconds):
    wav = os.path.join(tmp, name + ".wav")
    out = os.path.join(tmp, name + ".mp3")
    frames, data = pcm_sine(rate, channels, seconds)
    with open(wav, "wb") as f:
        f.write(make_wav_bytes(rate=rate, channels=channels, bits=16,
                               data=data))

    r = run_encode(bin_path, wav, out)
    if r.returncode != 0:
        raise AssertionError("%s: exit %d, stderr=%r" %
                             (name, r.returncode, r.stderr))
    if not os.path.exists(out):
        raise AssertionError("%s: no output file" % name)
    if os.path.exists(out + ".tmp"):
        raise AssertionError("%s: tmp file left behind" % name)

    prog = [l for l in r.stderr.splitlines() if l.startswith("PROGRESS ")]
    if not prog or int(prog[-1].split()[1]) != 100:
        raise AssertionError("%s: missing final progress; stderr=%r" %
                             (name, r.stderr))

    with open(out, "rb") as f:
        mp3 = f.read()
    parsed = parse_mp3(mp3)

    want_mono = (channels == 1)
    for fr in parsed:
        if fr["bitrate"] != 192000:
            raise AssertionError("%s: bitrate %d" % (name, fr["bitrate"]))
        if fr["rate"] != rate:
            raise AssertionError("%s: rate %d != %d" %
                                 (name, fr["rate"], rate))
        if want_mono != (fr["mode"] == 3):
            raise AssertionError("%s: channel mode %d for %d channels" %
                                 (name, fr["mode"], channels))

    first = parsed[0]["excerpt"]
    if not (b"Xing" in first or b"Info" in first or b"LAME" in first):
        raise AssertionError("%s: no gapless Info/LAME frame" % name)

    duration = sum(fr["samples"] for fr in parsed) / float(rate)
    expected = frames / float(rate)
    if abs(duration - expected) > 0.2:
        raise AssertionError("%s: duration %.3fs vs %.3fs" %
                             (name, duration, expected))

    print("  ok: %s (%d frames, %.3fs, %d bytes)" %
          (name, len(parsed), duration, len(mp3)))


def check_rejects(bin_path, tmp, name, wav_bytes, out, kbps="192",
                  want_msg=None, existing=None):
    wav = os.path.join(tmp, name + ".wav")
    with open(wav, "wb") as f:
        f.write(wav_bytes)

    if existing is not None:
        with open(out, "wb") as f:
            f.write(existing)
    elif os.path.exists(out):
        os.remove(out)

    r = run_encode(bin_path, wav, out, kbps)
    if r.returncode == 0:
        raise AssertionError("%s: expected failure, got success" % name)

    lines = [l for l in r.stderr.splitlines() if l.strip()]
    if len(lines) != 1 or not lines[0].startswith("mp3enc: "):
        raise AssertionError("%s: stderr not one 'mp3enc:' line: %r" %
                             (name, r.stderr))
    if want_msg and want_msg not in lines[0]:
        raise AssertionError("%s: stderr %r missing %r" %
                             (name, lines[0], want_msg))
    if os.path.exists(out + ".tmp"):
        raise AssertionError("%s: tmp file left behind" % name)
    if existing is not None:
        with open(out, "rb") as f:
            if f.read() != existing:
                raise AssertionError("%s: existing output was modified" % name)
    elif os.path.exists(out):
        raise AssertionError("%s: output file created on error" % name)

    print("  ok (rejected): %s -> %s" % (name, lines[0]))


def main():
    if len(sys.argv) != 3:
        print("usage: mp3enc_test.py <mp3enc> <tmpdir>", file=sys.stderr)
        return 2
    bin_path = os.path.abspath(sys.argv[1])
    tmp = sys.argv[2]
    os.makedirs(tmp, exist_ok=True)

    print("Valid encodes:")
    check_encode(bin_path, tmp, "s44_stereo", 44100, 2, 0.5)
    check_encode(bin_path, tmp, "s48_stereo", 48000, 2, 0.5)
    check_encode(bin_path, tmp, "s32_mono", 32000, 1, 0.5)

    print("Rejected inputs:")
    check_rejects(
        bin_path, tmp, "bad_8bit",
        make_wav_bytes(rate=44100, channels=1, bits=8),
        os.path.join(tmp, "bad_8bit.mp3"),
        want_msg="16-bit")
    check_rejects(
        bin_path, tmp, "bad_odd",
        make_wav_bytes(rate=44100, channels=2, bits=16, data=b"\x00" * 101),
        os.path.join(tmp, "bad_odd.mp3"),
        want_msg="frames")
    check_rejects(
        bin_path, tmp, "bad_header", b"RIFF\x24\x00\x00\x00WAVE",
        os.path.join(tmp, "bad_header.mp3"),
        want_msg="fmt chunk not found")
    check_rejects(
        bin_path, tmp, "bad_rate",
        make_wav_bytes(rate=22050, channels=1, bits=16),
        os.path.join(tmp, "bad_rate.mp3"),
        want_msg="kHz")
    check_rejects(
        bin_path, tmp, "bad_bitrate",
        make_wav_bytes(rate=44100, channels=2, bits=16),
        os.path.join(tmp, "bad_bitrate.mp3"), kbps="999",
        want_msg="bitrate")
    check_rejects(
        bin_path, tmp, "preserve",
        make_wav_bytes(rate=22050, channels=1, bits=16),
        os.path.join(tmp, "preserve.mp3"), existing=b"OLD")

    print("All mp3enc tests passed.")
    return 0


if __name__ == "__main__":
    sys.exit(main())
