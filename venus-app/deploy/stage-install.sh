#!/usr/bin/env bash
# Mac side. Copy only the installer inputs to a new private staging directory.
set -euo pipefail
if [[ $# != 3 || ! $1 =~ ^[a-zA-Z0-9_][a-zA-Z0-9_.-]*$ ||
      ! $2 =~ ^/[a-zA-Z0-9_/-]+$ || ! $3 =~ ^[a-zA-Z0-9_-]+$ ]]; then
    echo "Usage: bash deploy/stage-install.sh SSH_ALIAS MOUNT_PATH VOLUME_LABEL" >&2
    exit 2
fi
cd "$(dirname "$0")"
files=(install.sh updater.py service.py check-core.sh systemd/venus-{core,voice,update}.service systemd/venus-update.timer)
shasum -a 256 "${files[@]}"
COPYFILE_DISABLE=1 tar --format ustar -cf - "${files[@]}" |
    ssh -T -o ClearAllForwardings=yes -o ConnectTimeout=10 "$1" \
        "export VENUS_MOUNT=$2 VENUS_STORAGE_LABEL=$3;" '
    set -eu
    umask 077
    test "$(id -u)" != 0
    test "$(uname -m)" = aarch64
    test "$(findmnt -nro LABEL -M "$VENUS_MOUNT")" = "$VENUS_STORAGE_LABEL"
    test "$(findmnt -nro FSTYPE -M "$VENUS_MOUNT")" = ext4
    parent="$VENUS_MOUNT/venus-dev"
    test -d "$parent" && test ! -L "$parent" && test -w "$parent"
    stage=$(mktemp -d "$parent/install.XXXXXXXX")
    cd "$stage"
    tar --no-same-owner --no-same-permissions -xf -
    sha256sum install.sh updater.py service.py check-core.sh systemd/venus-core.service systemd/venus-voice.service systemd/venus-update.service systemd/venus-update.timer
    echo "Staged only. After reviewing the files, run on the Pi:"
    echo "cd $stage"
    echo "bash install.sh $VENUS_MOUNT $VENUS_STORAGE_LABEL"
'
