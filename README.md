# schwung-wav2mp3 — WAV to MP3 on the Ableton Move

A [Schwung](https://github.com/charlesvestal/schwung) tool for the Ableton
Move that turns the WAV files on your device into MP3s — on the Move itself,
with no computer in the loop. Browse your files, pick a WAV, press the jog
wheel: the MP3 lands in `UserLibrary/mp3`, ready to grab in one place.

## Why

Song Mode (and the sampler) write 44.1 kHz / 16-bit stereo WAVs — around 50 MB
for a five-minute song. That is a lot to copy off the device just to keep or
send a demo somewhere. This tool encodes them to **192 kbps** MP3s (about 7 MB
per song) on the Move, so they are small enough to share — for example with
[schwung-whatsapp](https://github.com/pdubucq/schwung-whatsapp) straight
to your phone — without ever reaching for a laptop.

Encoding is done by [shine](https://github.com/toots/shine), a fixed-point MP3
encoder: near-LAME quality (PEAQ 90.1 vs 90.2 at 128 kbps), about three times
faster than LAME, and under 2 MB of RAM. A five-minute song encodes in a few
seconds, on cores the audio engine does not use.

## Controls

```
 Jog          scroll the list
 Jog click    open a folder / convert the selected .wav / confirm / dismiss
 Back         up one folder; at UserLibrary, leave the tool
```

- **Browser** starts in **UserLibrary** (`/data/UserData/UserLibrary`), where
  your material lives — song-mode bounces are two levels down, under
  `Recordings/Song Mode`. **Folders are listed first**, then the `.wav` files
  of the current folder; anything that is not a folder or a `.wav` is hidden.
  Folders on top keeps them reachable while `Recordings/Song Mode` holds a lot
  of files.
- **Convert** — picking a `.wav` encodes it at a fixed **192 kbps** CBR; there
  is nothing to tweak. Every MP3 is written to **`UserLibrary/mp3`**
  (`/data/UserData/UserLibrary/mp3`) under the WAV's name, and the WAV is left
  alone. If that `.mp3` already exists you are asked before it is overwritten;
  WAVs with the same name from different folders share one MP3 there.
- **Progress** is shown while the encoder runs (*Converting `<name>` … 42%*),
  then the result: *Saved `<name>.mp3`* or the encoder's error line. Click
  dismisses back to the browser.
- If the background service is switched off, the tool says so — enable it on
  the module's page in Schwung Manager.

## Setup

You need:

- an Ableton Move running [Schwung](https://github.com/charlesvestal/schwung)
  **1.12.0 or newer** (module services).

### Install from Schwung Manager

Install **WAV to MP3** from the module manager
(`http://move.local:7700`) and enable its background service. On a first
install through the manager the service is switched on and started
automatically.

### Build from source

You need a computer with **Docker** (on Windows, Docker in *WSL* — the scripts
find it from Git Bash by themselves) and SSH access to the Move.

Set your Move's address once (all scripts use it):

```bash
export DEVICE=ableton@move.local   # or ableton@<your Move's IP address>
```

```bash
./scripts/build.sh      # cross-build for the Move (ARM64) into dist/
./scripts/install.sh    # copy the module to the Move
```

## On the Move

```
/data/UserData/UserLibrary/…                       your files
  Recordings/Song Mode/<name>_<timestamp>.wav      WAVs (your sources)
  mp3/<name>_<timestamp>.mp3                       every encoded MP3 lands here
/data/UserData/schwung/modules/tools/wav2mp3/
  module.json  ui.js  help.json  service.sh  mp3d  mp3enc  third_party/shine/
/data/UserData/schwung/services/wav2mp3.log        the encoder service's log
```

## How it works

- **A tool UI plus a small background service.** Schwung tool UIs run in
  QuickJS and cannot start programs, so the encoder lives in a module service
  that Schwung Manager supervises: it runs as `ableton`, at nice 10, on cores
  0–2 (core 3 is the audio callback's), and logs to
  `services/wav2mp3.log`. The tool talks to it over loopback HTTP
  (`127.0.0.1:18471`) and reads its progress from a small state file.
- **Tiny footprint.** The service does nothing when you are not converting: it
  exits cleanly after 20 s without work, so it uses no CPU and no memory
  between jobs. The tool asks Schwung Manager to start it when you open it (or
  again before a conversion), showing *Starting service…* briefly if it has to
  start. While it runs the manager keeps it at nice 10, on cores 0–2 and with
  idle I/O priority.
- **Disabling sticks.** The manager switches the service on at a first install.
  If you switch it off on the module page — for example before a gig — it
  stays off across reboots and updates (the switch lives in Schwung Manager's
  `services.json`). The tool never turns it back on; it only reports that the
  service is off.
- **`mp3d`** (Go, no cgo) is the service: it validates the requested path
  (must be a regular `.wav` inside `/data/UserData`), creates
  `UserLibrary/mp3` if needed, runs `mp3enc` on it, and reports progress and
  the result.
- **`mp3enc`** (C, linked against shine) parses the WAV and encodes: 16-bit PCM
  mono or stereo at 32 / 44.1 / 48 kHz — which includes everything Song Mode
  writes — into `<name>.mp3`. Anything else is refused with a clear message
  rather than producing a broken file. shine writes the same gapless Info
  frame as LAME, so players show the exact length. Output goes to a temporary
  file and is renamed only on success.
- **Browser listing** uses the QuickJS `os` module (`os.readdir` / `os.stat`),
  the same way Schwung's file-browser tool does.

## Development

```bash
./scripts/test.sh       # host tests (x86-64) in Docker: go test + mp3enc tests
./scripts/build.sh      # cross-build for the Move into dist/
./scripts/install.sh    # copy to the Move (DEVICE=…)
```

- Host-side tests build `mp3enc` for the host, encode a generated
  44.1k/16/stereo WAV and check the result (duration, decodable), plus the
  failure cases (8-bit, truncated header, odd sizes).
- `go test` covers `mp3d`: path validation (outside `/data/UserData`, symlink
  escapes, uppercase `.WAV`), busy handling, state-file transitions, clean
  shutdown on SIGTERM, and the idle exit.

### Release

The version lives in both `module.json` and `release.json`. Bump both, commit
and push, then build and publish:

```bash
./scripts/build.sh                     # cross-build into dist/ (Docker in WSL from Git Bash)
./scripts/release.sh 0.1.0             # uploads dist/wav2mp3-module.tar.gz to GitHub release v0.1.0
./scripts/release.sh 0.1.0 --draft     # review on GitHub first
```

`release.sh` needs the GitHub CLI (`gh`, logged in). It uploads the tarball
already in `dist/`; pass `--build` and/or `--test` to run `scripts/build.sh`
and `scripts/test.sh` first.

## Layout

```
module.json                 the Schwung module manifest (tool + service)
ui.js                       the Move UI: browser, convert, result screens
help.json                   on-device help
service.sh                  service entry: exec's mp3d
cmd/mp3d/                   the daemon: HTTP on 127.0.0.1:18471, job runner, state.json
src/mp3enc.c                WAV header parsing + shine encode CLI
third_party/shine/          vendored shine 4.0 sources + licence
scripts/                    build.sh, test.sh, install.sh, release.sh
PLAN.md                     design plan
```

## Licence

MIT — see [LICENSE](LICENSE). Third-party components are listed in
[THIRD_PARTY_LICENSES.md](THIRD_PARTY_LICENSES.md); the bundled MP3 encoder,
shine, is LGPL-2.0-or-later and its licence and notice ship with the module.
