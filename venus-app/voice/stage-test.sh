#!/usr/bin/env bash
# Mac -> isolated Pi development directory. No Git operations or device access.
set -euo pipefail
mode=${4:-meter}
if [[ $# -lt 3 || $# -gt 4 || ! $mode =~ ^(meter|--wake|--training|--check-link)$ ||
      ! $1 =~ ^[a-zA-Z0-9_][a-zA-Z0-9_.-]*$ ||
      ! $2 =~ ^/[a-zA-Z0-9_/-]+$ || ! $3 =~ ^[a-zA-Z0-9_-]+$ ]]; then
    echo "Usage: bash stage-test.sh SSH_ALIAS MOUNT_PATH VOLUME_LABEL [--wake|--training]" >&2
    exit 2
fi
cd "$(dirname "$0")"
# Explicit list includes uncommitted test files and excludes any local YAML.
forward=(-o ClearAllForwardings=yes)
files=(main.py meter.py voice_config.py pyproject.toml uv.lock
       voice.example.yaml tests/conftest.py tests/test_config.py tests/test_pcm.py tests/test_meter.py)
if [[ $mode == --check-link ]]; then
    # Internal mode for check-link.py. Stage only the synthetic client.
    [[ ${VENUS_TEST_ADDR:-} =~ ^127\.0\.0\.1:[0-9]{1,5}$ ]] || exit 2
    forward=(-o ControlPath=none -o ExitOnForwardFailure=yes -R "127.0.0.1:18100:$VENUS_TEST_ADDR")
    files=(core_link.py pyproject.toml uv.lock)
elif [[ $mode == --wake ]]; then
    files+=(wake.py tests/test_wake.py playback.py tests/test_playback.py session.py tests/test_session.py
            ring.py tests/test_ring.py cancel.py tests/test_cancel.py core_link.py tests/test_core_link.py
            benchmark/handsfree.py benchmark/score.py benchmark/tune.py
            models/hey_venus.json models/hey_venus.tflite)
elif [[ $mode == --training ]]; then
    # Never archive a training directory wholesale. Data stays on the Pi.
    files=(main.py pyproject.toml uv.lock training/v2/collect.py training/v2/console.py training/v2/test_collect.py
           training/v2/README.md training/v2/.gitignore)
fi
for file in "${files[@]}"; do
    [[ -f $file && ! -L $file ]] || { echo "Missing or linked file: $file" >&2; exit 1; }
done
{
    # A separate line before the tar stream keeps the credential off disk.
    if [[ $mode == --check-link ]]; then cat; fi
    COPYFILE_DISABLE=1 tar --format ustar -cf - "${files[@]}"
} | ssh -T "${forward[@]}" -o ConnectTimeout=10 "$1" \
        "export VENUS_MOUNT=$2 VENUS_STORAGE_LABEL=$3 VENUS_MODE=$mode;" '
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
    if test "$VENUS_MODE" = --check-link; then
        IFS= read -r VENUS_VOICE_TOKEN
    fi
    tar --no-same-owner --no-same-permissions -xf - -C "$dest"
    if test "$VENUS_MODE" = --check-link; then
        cd "$dest"
        echo "Isolated Voice check in $dest"
        export PATH="$HOME/.local/bin:$PATH" UV_LINK_MODE=copy VENUS_VOICE_TOKEN
        export VENUS_CORE_WS=ws://127.0.0.1:18100/ws/voice
        exec uv run --locked python core_link.py --check --reconnect
    fi
    if test "$VENUS_MODE" = --training; then
        ln -s "$data" "$dest/training/v2/data"
        echo "Private training data: $data"
    fi
    echo "Staged only. On the Pi run:"
    echo "cd $dest"
'
