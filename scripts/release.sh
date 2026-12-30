#!/usr/bin/env bash
# Refresh release.json from module.json and print the release asset path.
#   ./scripts/release.sh [github-owner]
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/.." && pwd)"
cd "$REPO_ROOT"

VERSION="$(sed -n 's/.*"version"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' module.json | head -n 1)"
if [ -z "$VERSION" ]; then
    echo "Error: could not read version from module.json" >&2
    exit 1
fi

OWNER="${1:-${GITHUB_OWNER:-}}"
if [ -z "$OWNER" ]; then
    URL="$(git remote get-url origin 2>/dev/null || true)"
    if [ -n "$URL" ]; then
        OWNER="$(printf '%s' "$URL" | sed -E 's#.*[:/]([^/]+)/[^/]+(\.git)?$#\1#')"
    fi
fi
OWNER="${OWNER:-pdubucq}"

cat > release.json <<EOF
{
  "version": "$VERSION",
  "download_url": "https://github.com/$OWNER/schwung-wav2mp3/releases/download/v$VERSION/wav2mp3-module.tar.gz"
}
EOF

cat release.json
echo ""
echo "Attach dist/wav2mp3-module.tar.gz to release v$VERSION."
