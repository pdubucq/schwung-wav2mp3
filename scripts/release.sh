#!/usr/bin/env bash
# Publish a GitHub release with the module tarball already built in dist/.
#
# Usage:  ./scripts/release.sh 0.1.0
#         ./scripts/release.sh 0.1.0 --build         # run ./scripts/build.sh first
#         ./scripts/release.sh 0.1.0 --test          # run ./scripts/test.sh first
#         ./scripts/release.sh 0.1.0 --draft         # review on GitHub first
#         ./scripts/release.sh 0.1.0 --notes "text"  # default: generated from commits
#         ./scripts/release.sh 0.1.0 --build --test  # both, tests first
#
# Needs the GitHub CLI (`gh`, logged in via `gh auth login`). The default
# uploads dist/wav2mp3-module.tar.gz as it is, so it works from Git Bash even
# when Docker is only in WSL; --build/--test run the Docker scripts yourself
# first (they work from Git Bash too via WSL).
#
# The version must already be in module.json and release.json - those are what
# end up on the device and in Schwung's module manager, so a release whose tag
# disagrees with them would install as the wrong version.
# Bump both, commit, push, build (./scripts/build.sh), then run this.
#
# Asset: wav2mp3-module.tar.gz. The name carries no version on purpose, so
# .../releases/latest/download/wav2mp3-module.tar.gz always resolves.

set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
REPO_ROOT="$(dirname "$SCRIPT_DIR")"
cd "$REPO_ROOT"

fail() { echo "FAIL: $*" >&2; exit 1; }

VERSION=""
DRAFT=0
BUILD=0
TEST=0
NOTES=""

while [ $# -gt 0 ]; do
    case "$1" in
        --draft)       DRAFT=1 ;;
        --build)       BUILD=1 ;;
        --test)        TEST=1 ;;
        --notes)       shift; [ $# -gt 0 ] || fail "--notes needs a value"; NOTES="$1" ;;
        -h|--help)     sed -n '2,19p' "$0" | sed 's/^# \{0,1\}//'; exit 0 ;;
        -*)            fail "unknown option: $1" ;;
        *)             [ -z "$VERSION" ] || fail "version given twice"; VERSION="${1#v}" ;;
    esac
    shift
done

[ -n "$VERSION" ] || fail "usage: ./scripts/release.sh <version>   e.g. 0.1.0"
echo "$VERSION" | grep -Eq '^[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.]+)?$' \
    || fail "'$VERSION' is not a semantic version (expected X.Y.Z)"

TAG="v$VERSION"
MODULE_JSON="module.json"
ASSET="dist/wav2mp3-module.tar.gz"

# ---------------------------------------------------------------------
# Preconditions. All of these are cheap and all of them are cheaper to find out
# before a build or upload than after.
# ---------------------------------------------------------------------
command -v gh >/dev/null 2>&1 || fail "GitHub CLI not found. Install it from https://cli.github.com/"
gh auth status >/dev/null 2>&1 || fail "gh is not logged in. Run: gh auth login"

git diff --quiet && git diff --cached --quiet \
    || fail "uncommitted changes to tracked files. Commit or stash them - a release must be reproducible from a commit."

BRANCH="$(git rev-parse --abbrev-ref HEAD)"
[ "$BRANCH" = "main" ] || fail "on branch '$BRANCH'. Release from main."

git fetch --quiet origin main --tags
[ "$(git rev-parse HEAD)" = "$(git rev-parse origin/main)" ] \
    || fail "HEAD differs from origin/main. Push (or pull) first, so the tag lands on a commit that exists on GitHub."

if git rev-parse -q --verify "refs/tags/$TAG" >/dev/null || \
   git ls-remote --exit-code --tags origin "refs/tags/$TAG" >/dev/null 2>&1; then
    fail "tag $TAG already exists."
fi

MANIFEST_VERSION="$(sed -n 's/.*"version"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' "$MODULE_JSON" | head -1)"
[ "$MANIFEST_VERSION" = "$VERSION" ] \
    || fail "$MODULE_JSON says version '$MANIFEST_VERSION', not '$VERSION'. Update it, commit and push first."
grep -q "\"version\"[[:space:]]*:[[:space:]]*\"$VERSION\"" release.json \
    && grep -q "/releases/download/$TAG/" release.json \
    || fail "release.json does not name version $VERSION and its $TAG download URL. Update it, commit and push first."

echo "=== releasing $TAG from $(git rev-parse --short HEAD) ==="

if [ "$TEST" -eq 1 ]; then
    bash ./scripts/test.sh
fi
if [ "$BUILD" -eq 1 ]; then
    bash ./scripts/build.sh
fi

[ -f "$ASSET" ] || fail "$ASSET not found. Run ./scripts/build.sh (or pass --build) first."

# The thing on GitHub must be the thing the manifest describes.
tar -xzOf "$ASSET" wav2mp3/module.json | grep -q "\"version\"[[:space:]]*:[[:space:]]*\"$VERSION\"" \
    || fail "$ASSET contains a module.json that is not version $VERSION. Rebuild or rebuild with ./scripts/build.sh."

echo ""
echo "=== uploading $ASSET ($(du -h "$ASSET" | cut -f1)) ==="

ARGS=(release create "$TAG" "$ASSET"
      --target "$(git rev-parse HEAD)"
      --title "WAV to MP3 for Schwung $VERSION")

if [ -n "$NOTES" ]; then
    ARGS+=(--notes "$NOTES")
else
    ARGS+=(--generate-notes)
fi
[ "$DRAFT" -eq 1 ] && ARGS+=(--draft)
case "$VERSION" in *-*) ARGS+=(--prerelease) ;; esac

gh "${ARGS[@]}"

echo ""
echo "Released $TAG"
[ "$DRAFT" -eq 1 ] && echo "(draft - publish it from the GitHub releases page)"
exit 0
