#!/usr/bin/env bash
# Copy the built wav2mp3 module to the Move.
#
#   export DEVICE=ableton@move.local   # or ableton@<your Move's IP>
#   ./scripts/build.sh
#   ./scripts/install.sh
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/.." && pwd)"
DIST="$REPO_ROOT/dist/wav2mp3"
DEVICE="${DEVICE:-ableton@move.local}"
REMOTE_DIR="/data/UserData/schwung/modules/tools/wav2mp3"

if [ ! -d "$DIST" ]; then
    echo "Error: $DIST not found. Run ./scripts/build.sh first." >&2
    exit 1
fi

echo "Installing wav2mp3 to $DEVICE:$REMOTE_DIR ..."
ssh "$DEVICE" "mkdir -p '$REMOTE_DIR/third_party/shine'"
scp -r "$DIST"/. "$DEVICE:$REMOTE_DIR/"
ssh "$DEVICE" "chmod -R a+rwX '$REMOTE_DIR'; chmod +x '$REMOTE_DIR/service.sh' '$REMOTE_DIR/mp3d' '$REMOTE_DIR/mp3enc'"

# Enable the module's service through the manager's local API (best effort).
ssh "$DEVICE" "wget -q -O /dev/null --post-data='' http://127.0.0.1:7700/api/services/wav2mp3/enable || true"

echo ""
echo "Installed. The service starts automatically; open the tool under Tools in Schwung."
