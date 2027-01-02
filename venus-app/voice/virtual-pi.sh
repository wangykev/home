#!/usr/bin/env bash
# Run the virtual home on the Pi: pretend lights, TV, board and doors, with the
# ReSpeaker as Venus's ears and voice. Ctrl+C stops it and shows how long each
# step took. Extra options go to session.py, such as --speaker NAME.
set -euo pipefail
cd "$(dirname "$0")/.."
root=$PWD
umask 077
[[ -f voice/turn/serve.py && -x venus-core && -x .venv/bin/python ]] || {
    echo "Run this on the Pi, in the folder that benchmark/run.sh … --gemini made." >&2; exit 1; }
[[ -s ~/.venus/gemini.key ]] || { echo "Save the Gemini key in ~/.venus/gemini.key first." >&2; exit 1; }
[[ -f build/speech/hello.wav ]] || bash voice/get-voice.sh
[[ -x build/turn/venv/bin/python ]] || bash voice/get-turn.sh

export VENUS_LISTEN_ADDR=127.0.0.1:18100 VENUS_CORE_WS=ws://127.0.0.1:18100/ws/voice
if curl -s -o /dev/null --max-time 2 "http://$VENUS_LISTEN_ADDR/health"; then
    echo "Another Core already uses port 18100. Stop it first." >&2; exit 1
fi
VENUS_VOICE_TOKEN=$(openssl rand -hex 32)
export VENUS_VOICE_TOKEN VENUS_DATA_DIR="$root/data/virtual"
mkdir -p "$VENUS_DATA_DIR" core # Core looks for its programs beside the folder it runs in.
log=$VENUS_DATA_DIR/core.log
times=$VENUS_DATA_DIR/latency-$(date +%Y%m%d-%H%M%S).jsonl
export VENUS_LATENCY_FILE=$times
(cd core && exec "$root/venus-core" --virtual) 2> "$log" < /dev/null &
core=$!
finish() {
    trap - EXIT
    kill "$core" 2>/dev/null || true
    wait "$core" 2>/dev/null || true
    if [[ -s $times ]]; then
        echo
        PYTHONPATH=voice .venv/bin/python -B -m benchmark.latency --report "$times" || true
        echo "Saved in $times, without your words."
    fi
}
trap finish EXIT
for _ in {1..60}; do
    if curl -s -o /dev/null --max-time 1 "http://$VENUS_LISTEN_ADDR/health"; then up=1; break; fi
    kill -0 "$core" 2>/dev/null || break
    sleep 0.5
done
[[ -n ${up:-} ]] || { echo "Core didn't start:" >&2; tail -n 5 "$log" >&2; exit 1; }

echo "The home is on http://127.0.0.1:18100/. To see it on another computer, run this there:"
echo "  ssh -N -L 127.0.0.1:18101:127.0.0.1:18100 $(whoami)@$(hostname)"
echo "and open http://127.0.0.1:18101/"
wake=()
if [[ ! -f voice/models/hey_venus.tflite || ! -f voice/models/hey_venus.json ]]; then
    wake=(--button)
    echo "No wake word model yet, so press Enter here, or “Hey Venus” on the page, before each request."
fi
trap : INT # Ctrl+C is for Voice, and then the times are shown.
.venv/bin/python -B voice/session.py --venus --always --ring ${wake[@]+"${wake[@]}"} "$@" || true
