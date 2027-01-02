#!/usr/bin/env bash
# Launch from the Mac. With an SSH target, only the Pi runs Whisper.
set -euo pipefail
cd "$(dirname "$0")/../.."
trial=tune
if [[ $# == 5 ]]; then
    case "$5" in
        --auto) trial=auto ;;
        --handsfree) trial=handsfree ;;
        --gemini) trial=gemini ;;
        --turn) trial=turn ;;
    esac
fi
reuse=${4:-}
if [[ $# != 0 && ( ( $# != 3 && $# != 4 && $trial == tune ) ||
      ( $# -ge 4 && ! $reuse =~ ^speech-bench[.][a-zA-Z0-9]{8}$ ) || ! $1 =~ ^[a-zA-Z0-9_][a-zA-Z0-9_.-]*$ ||
      ! $2 =~ ^/[a-zA-Z0-9_/-]+$ || ! $3 =~ ^[a-zA-Z0-9_-]+$ ) ]]; then
    echo "Usage: bash voice/benchmark/run.sh [SSH_ALIAS MOUNT_PATH VOLUME_LABEL [speech-bench.XXXXXXXX [--auto|--handsfree|--gemini|--turn]]]" >&2
    exit 2
fi
echo "Synthetic commands  ·  mic and speakers off"
if [[ $# == 0 ]]; then
    whisper-cli --version
    bash voice/get-whisper.sh
    python3 voice/benchmark/fixtures.py | python3 voice/benchmark/score.py
    exit 0
fi

# Explicit allowlist. Hands-free trials include the selected wake pair.
files=(voice/benchmark/score.py voice/benchmark/prepare-pi.sh voice/get-whisper.sh)
if [[ -n $reuse ]]; then
    files=(voice/benchmark/score.py voice/benchmark/tune.py voice/benchmark/warm.cpp
           voice/benchmark/build-warm.sh voice/main.py)
fi
if [[ $trial != tune ]]; then
    files+=(voice/meter.py voice/voice_config.py voice/voice.example.yaml voice/pyproject.toml voice/uv.lock)
    if [[ $trial == handsfree || $trial == gemini ]]; then
        files+=(voice/session.py voice/pause.py voice/playback.py voice/wake.py voice/ring.py voice/core_link.py
                voice/benchmark/handsfree.py voice/check_handsfree.py
                voice/benchmark/latency.py voice/cancel.py voice/get-turn.sh voice/live.py voice/turn/serve.py voice/turn/hear.py voice/turn/detect.py voice/turn/get_models.py)
        # The virtual home has a button for until there is a wake word.
        if [[ $trial == handsfree || -e voice/models/hey_venus.tflite || -e voice/models/hey_venus.json ]]; then
            files+=(voice/models/hey_venus.json voice/models/hey_venus.tflite)
        fi
    elif [[ $trial == turn ]]; then
        files+=(voice/turn/compare.py voice/turn/detect.py voice/turn/speech.py voice/turn/get_models.py
                voice/turn/requirements.txt voice/turn/test_turn.py)
    else
        files+=(voice/auto.py voice/endpoint.py)
    fi
fi
if [[ $trial == gemini ]]; then
    tmp=$(mktemp -d)
    trap 'rm -f "$tmp/venus-core" "$tmp/commit"; rmdir "$tmp"' EXIT
    { git rev-parse HEAD && git status --short; } > "$tmp/commit" 2>/dev/null || echo unknown > "$tmp/commit"
    (cd core && CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -buildvcs=false -trimpath -o "$tmp/venus-core" .)
    files+=(voice/chat.sh voice/get-voice.sh voice/get-spotify.sh voice/virtual-pi.sh voice/diary.py)
fi
sha=$(sed -n 's/^sha=//p' voice/get-whisper.sh)
[[ $sha =~ ^[0-9a-f]{64}$ ]] || exit 1
for file in "${files[@]}"; do
    [[ -f $file && ! -L $file ]] || { echo "Missing or linked file: $file" >&2; exit 1; }
done
clips=
if [[ $trial != turn ]]; then clips=$(python3 voice/benchmark/fixtures.py "--$trial"); fi
echo "Running Whisper on the Pi…"
remote=(ssh -T -o ClearAllForwardings=yes -o ConnectTimeout=10)
if [[ -n ${VENUS_SSH_CONTROL:-} ]]; then
    # When using a temporary master, never fall back to a separate login.
    remote+=(-S "$VENUS_SSH_CONTROL" -o BatchMode=yes -o ProxyCommand=false)
fi
{
    extra=()
    if [[ $trial == gemini ]]; then extra=(-C "$tmp" venus-core commit); fi
    COPYFILE_DISABLE=1 tar --format ustar -cf - "${files[@]}" ${extra[@]+"${extra[@]}"} | base64 | tr -d '\n'
    printf '\n%s\n' "$clips"
} | "${remote[@]}" "$1" \
    "export VENUS_MOUNT=$2 VENUS_LABEL=$3 REUSE=$reuse MODEL_SHA=$sha TRIAL=$trial;" '
    set -eu
    umask 077
    test "$(id -u)" != 0 && test "$(uname -m)" = aarch64 || exit 1
    test "$(findmnt -nro LABEL -M "$VENUS_MOUNT")" = "$VENUS_LABEL"
    test "$(findmnt -nro FSTYPE -M "$VENUS_MOUNT")" = ext4
    parent="$VENUS_MOUNT/venus-dev"
    test -d "$parent" && test ! -L "$parent" && test -w "$parent" || exit 1
    if test -n "$REUSE"; then
        bench="$parent/$REUSE"
        test -d "$bench" && test ! -L "$bench" && test ! -L "$bench/build" || exit 1
        test "$(stat -c %u:%a "$bench")" = "$(id -u):700"
        test -f "$bench/build/CMakeCache.txt"
        cd "$(mktemp -d "$bench/$TRIAL.XXXXXXXX")"
    else
        cd "$(mktemp -d "$parent/speech-bench.XXXXXXXX")"
    fi
    echo "Isolated Pi test: $PWD"
    IFS= read -r code
    printf "%s" "$code" | base64 -d | tar --no-same-owner --no-same-permissions -xf -
    if test -n "$REUSE"; then
        bash voice/benchmark/build-warm.sh "$MODEL_SHA" </dev/null
        if test "$TRIAL" != tune; then
            export PATH="$HOME/.local/bin:$PATH"
            export HOME="$PWD" TMPDIR="$PWD" UV_CACHE_DIR="$PWD/.uv-cache" UV_LINK_MODE=copy
            export UV_PROJECT_ENVIRONMENT="$PWD/.venv" UV_PYTHON_DOWNLOADS=never
            if test "$TRIAL" = turn; then
                uv venv --python /usr/bin/python3 .venv </dev/null
                uv pip install --python .venv/bin/python -r voice/turn/requirements.txt </dev/null
                .venv/bin/python -B voice/turn/get_models.py
                .venv/bin/python -B -m pytest -q -p no:cacheprovider voice/turn
                echo "On the Pi: cd $PWD"
                echo "Then: .venv/bin/python -B voice/turn/compare.py --pi --guided --google --whisper"
                exit
            fi
            group=endpoint
            if test "$TRIAL" != auto; then group=meter; fi
            uv sync --project voice --locked --only-group "$group" --python /usr/bin/python3 </dev/null
            echo "On the Pi: cd $PWD"
            if test "$TRIAL" = gemini; then
                echo "For typed replies: bash voice/chat.sh --text"
                echo "For live speech: bash voice/chat.sh --seconds 60"
                echo "For the virtual home: bash voice/virtual-pi.sh"
                exec ./venus-core --check-chat
            fi
            if test "$TRIAL" = handsfree; then
                echo "For live speech: .venv/bin/python -B voice/session.py --whisper --seconds 60 --follow-up-seconds 8"
                exec .venv/bin/python -B voice/check_handsfree.py
            fi
            echo "For live speech: .venv/bin/python -B voice/auto.py --mic"
            exec .venv/bin/python -B voice/auto.py --check
        fi
        exec python3 -B -m voice.benchmark.tune
    fi
    export PATH="$PWD/build/bin:$HOME/.local/bin:$PATH" UV_LINK_MODE=copy
    bash voice/benchmark/prepare-pi.sh </dev/null
    exec python3 voice/benchmark/score.py
'
