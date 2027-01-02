#!/usr/bin/env bash
# Run the virtual home on the Pi: pretend lights, TV, board and doors, with the
# ReSpeaker as Venus's ears and voice. Ctrl+C stops it, shows how long each step
# took, and packs a report with the sound, words and timing of every request.
# --no-recording leaves all that out. Other options go to session.py.
set -euo pipefail
cd "$(dirname "$0")/.."
root=$PWD
umask 077
keep=1
if [[ ${1:-} == --no-recording ]]; then keep=; shift; fi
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
name=venus-report-$(date +%Y%m%d-%H%M%S)
report=$root/reports/$name
mkdir -p "$VENUS_DATA_DIR" "$report" core # Core looks for its programs beside the folder it runs in.
log=$report/core.log
times=$report/latency.jsonl
about() { # One bad answer mustn't stop the rest.
    { echo "== $1"; PYTHONPATH=voice .venv/bin/python -B voice/diary.py; } >> "$report/about.txt" 2>&1 || true
}
{
    echo "Commit: $(cat commit 2>/dev/null || echo unknown)"
    for key in gemini gemini2 gemini-search elevenlabs elevenlabs2 fish; do
        [[ -s ~/.venus/$key.key ]] && echo "Has $key.key" || echo "No $key.key"
    done
    env | grep -E '^VENUS_(SPEECH|EARS|LOCAL_VOICE)=' || true
    echo "Options: $*"
} > "$report/about.txt"
about Before
export VENUS_LATENCY_FILE=$times
(cd core && exec "$root/venus-core" --virtual) 2> "$log" < /dev/null &
core=$!
finish() {
    trap - EXIT
    kill "$core" 2>/dev/null || true
    wait "$core" 2>/dev/null || true
    if [[ -s $times ]]; then
        echo
        PYTHONPATH=voice .venv/bin/python -B -m benchmark.latency --report "$times" | tee "$report/times.txt" || true
    fi
    about After
    tar czf "$report.tar.gz" -C "$root/reports" "$name"
    echo
    echo "Everything from this run is in one file ($(du -h "$report.tar.gz" | cut -f1)):"
    echo "  $report.tar.gz"
    echo "Copy it from the Pi with:"
    echo "  scp $(whoami)@$(hostname):$report.tar.gz ~/Downloads/"
    if [[ -n $keep ]]; then echo "It has recordings of everybody who talked. Send it privately, and never put it on GitHub."; fi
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
save=()
if [[ -n $keep ]]; then
    save=(--save "$report")
    echo
    echo "RECORDING: the sound and words of each request are saved on this Pi, from 3 seconds before it until"
    echo "8 seconds after. Tell anybody nearby. Start with --no-recording to leave that out."
    echo "When something goes wrong, type what happened and press Enter, such as: she answered the TV"
    echo
fi
trap : INT # Ctrl+C is for Voice, and then the times are shown.
.venv/bin/python -B voice/session.py --venus --always --ring ${wake[@]+"${wake[@]}"} ${save[@]+"${save[@]}"} "$@" \
    2> >(tee -i "$report/errors.txt" >&2) || true
