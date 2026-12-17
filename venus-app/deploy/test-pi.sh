#!/usr/bin/env bash
# Run from the Mac. Transfer only the reviewed updater, never the checkout.
set -euo pipefail
# Only pass simple values to the remote shell. Keep site-specific settings local.
if [[ $# != 3 || ! $1 =~ ^[a-zA-Z0-9_][a-zA-Z0-9_.-]*$ ||
      ! $2 =~ ^/[a-zA-Z0-9_/-]+$ || ! $3 =~ ^[a-zA-Z0-9_-]+$ ]]; then
    echo "Usage: bash deploy/test-pi.sh SSH_ALIAS MOUNT_PATH VOLUME_LABEL" >&2
    exit 2
fi
cd "$(dirname "$0")"

# The remote command consumes stdin as data, not shell commands.
ssh -T -o ClearAllForwardings=yes -o ConnectTimeout=10 "$1" \
    "export VENUS_MOUNT=$2 VENUS_STORAGE_LABEL=$3;" '
    set -eu
    umask 077
    export PATH="$HOME/.local/bin:$PATH"
    test "$(id -u)" != 0 && test "$(uname -m)" = aarch64 ||
        { echo "Expected an unprivileged Linux ARM64 account." >&2; exit 1; }
    python3 -c "import sys; sys.exit(sys.version_info < (3, 11))"
    uv --version
    mount=$VENUS_MOUNT
    parent=$mount/venus-dev
    test "$(findmnt -nro LABEL -M "$mount")" = "$VENUS_STORAGE_LABEL" &&
        test "$(findmnt -nro FSTYPE -M "$mount")" = ext4 &&
        test -d "$parent" && test ! -L "$parent" && test -w "$parent" ||
        { echo "Check the development directory and NVMe mount." >&2; exit 1; }

    lab=$(mktemp -d "$parent/rehearsal.XXXXXXXX")
    cd "$lab"
    echo "Isolated test directory: $lab"
    cat > updater.py
    root=$(mktemp -d "$lab/update.XXXXXXXX")
    echo "Updater root: $root"

    # Use a private, checksum-pinned CLI without modifying the system or signing in.
    cli=gh_2.108.0_linux_arm64
    curl --proto "=https" --proto-redir "=https" -fsSL --max-time 120 \
        "https://github.com/cli/cli/releases/download/v2.108.0/$cli.tar.gz" -o gh.tar.gz
    echo "46bb1b078dc84ce817b6a14dc1eeb3e1d7c7e6c16f61a84b73ed8a2f4466df02  gh.tar.gz" | sha256sum -c -
    tar -xOzf gh.tar.gz "$cli/bin/gh" > gh
    chmod 700 gh
    export PATH="$lab:$PATH"
    gh --version

    python3 -I updater.py apply "$root"
    before=$(readlink "$root/current")
    python3 -I updater.py apply "$root"
    test "$(readlink "$root/current")" = "$before"
    python3 -I updater.py test-rollback "$root"
    test "$(readlink "$root/current")" = "$before"
    echo "PASS: initial activation, repeat check and rollback. No services started."
' < updater.py
