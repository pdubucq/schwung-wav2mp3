# Shared by build.sh and test.sh: find Docker and the repository path to mount.
#
# On Windows Git Bash there is no Docker in the shell - it lives in WSL - so
# run Docker there, with MSYS_NO_PATHCONV=1 so Git Bash does not rewrite the
# container paths (/work) into Windows paths. WSL_DISTRO picks the distribution
# (default Ubuntu).
#
# Source from the repository root; sets:
#   run_docker  function that runs docker
#   DOCKER_REPO the repository path as Docker sees it
#   USER_ARGS   -u uid:gid on Linux/macOS, empty on Windows

case "$(uname -s)" in
    MINGW*|MSYS*|CYGWIN*)
        WSL_BIN="$(command -v wsl.exe 2>/dev/null || command -v wsl 2>/dev/null || true)"
        if [ -n "$WSL_BIN" ]; then
            DOCKER_REPO="$(MSYS_NO_PATHCONV=1 "$WSL_BIN" wslpath -a -u "$(pwd -W)")"
            run_docker() { MSYS_NO_PATHCONV=1 "$WSL_BIN" -d "${WSL_DISTRO:-Ubuntu}" -- docker "$@"; }
        elif command -v docker >/dev/null 2>&1; then
            DOCKER_REPO="$(cygpath -m "$(pwd)")"
            run_docker() { MSYS_NO_PATHCONV=1 docker "$@"; }
        else
            echo "Error: Docker not found (on Windows, install Docker in WSL)." >&2
            exit 1
        fi
        USER_ARGS=()
        ;;
    *)
        if ! command -v docker >/dev/null 2>&1; then
            echo "Error: docker not found." >&2
            exit 1
        fi
        DOCKER_REPO="$(pwd)"
        run_docker() { docker "$@"; }
        USER_ARGS=(-u "$(id -u):$(id -g)")
        ;;
esac
