#!/usr/bin/env bash
# Mac -> isolated Pi development directory. No Git operations or device access.
set -euo pipefail
if [[ ( $# != 3 && ( $# != 4 || ( ${4:-} != --wake && ${4:-} != --training ) ) ) ||
      ! $1 =~ ^[a-zA-Z0-9_][a-zA-Z0-9_.-]*$ ||
      ! $2 =~ ^/[a-zA-Z0-9_/-]+$ || ! $3 =~ ^[a-zA-Z0-9_-]+$ ]]; then
    echo "Usage: bash stage-test.sh SSH_ALIAS MOUNT_PATH VOLUME_LABEL [--wake|--training]" >&2
    exit 2
fi
cd "$(dirname "$0")"
# Explicit list includes uncommitted test files and excludes any local YAML.
files=(main.py meter.py voice_config.py pyproject.toml uv.lock
       voice.example.yaml tests/conftest.py tests/test_config.py tests/test_pcm.py tests/test_meter.py)
if [[ ${4:-} == --wake ]]; then
    files+=(wake.py tests/test_wake.py session.py tests/test_session.py
            ring.py tests/test_ring.py
            models/hey_venus.json models/hey_venus.tflite)
elif [[ ${4:-} == --training ]]; then
    # Never archive a training directory wholesale. Data stays on the Pi.
    files=(main.py pyproject.toml uv.lock training/v2/collect.py training/v2/console.py training/v2/test_collect.py
           training/v2/README.md training/v2/.gitignore)
fi
for file in "${files[@]}"; do
    [[ -f $file && ! -L $file ]] || { echo "Missing or linked file: $file" >&2; exit 1; }
done
COPYFILE_DISABLE=1 tar --format ustar -cf - "${files[@]}" |
    ssh -T -o ClearAllForwardings=yes -o ConnectTimeout=10 "$1" \
        "export VENUS_MOUNT=$2 VENUS_STORAGE_LABEL=$3 VENUS_MODE=${4:-meter};" '
    set -eu
    umask 077
    test "$(id -u)" != 0
    test "$(uname -m)" = aarch64
    test "$(findmnt -nro LABEL -M "$VENUS_MOUNT")" = "$VENUS_STORAGE_LABEL"
    test "$(findmnt -nro FSTYPE -M "$VENUS_MOUNT")" = ext4
    parent="$VENUS_MOUNT/venus-dev"
    test -d "$parent" && test ! -L "$parent" && test -w "$parent" || exit 1
    if test "$VENUS_MODE" = --training; then
        data="$parent/hey-venus-v2"
        if ! test -e "$data"; then mkdir -m 700 "$data"; fi
        test -d "$data" && test ! -L "$data" || exit 1
        test "$(stat -c %u:%a "$data")" = "$(id -u):700" || exit 1
        dest=$(mktemp -d "$parent/collector.XXXXXXXX")
    else
        dest=$(mktemp -d "$parent/meter.XXXXXXXX")
    fi
    tar --no-same-owner --no-same-permissions -xf - -C "$dest"
    if test "$VENUS_MODE" = --training; then
        ln -s "$data" "$dest/training/v2/data"
        echo "Private training data: $data"
    fi
    echo "Staged only. On the Pi run:"
    echo "cd $dest"
'
