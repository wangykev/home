#!/usr/bin/env bash
# Which of Pocket TTS's Eve models can this Raspberry Pi speak with, without gaps?
# Shows where each gap is, with the Pi idle and busy. Takes a few minutes. Needs no keys,
# speaker or sudo. Downloads about 400 MB into ~/venus-voice-test and changes
# nothing else. Delete that folder afterwards.
set -euo pipefail
case "$(uname -s)-$(uname -m)" in
    Linux-aarch64) name=pocket-tts-4.0.1-aarch64-unknown-linux-gnu.tar.gz
        sha=ca370c546733156a4eefddab9755f0e10579f899cd43eafd966335b786f5445a ;;
    Linux-x86_64) name=pocket-tts-4.0.1-x86_64-unknown-linux-gnu.tar.gz
        sha=f89e1d3c85d5290796eb732407f3ef563243504f01473caf2c8640e5402ba79f ;;
    *) echo "This needs 64-bit Linux." >&2; exit 1 ;;
esac
mkdir -p ~/venus-voice-test
cd ~/venus-voice-test
if [[ ! -f $name ]]; then
    curl --fail --location --proto '=https' --retry 2 --output "$name.part" \
        "https://github.com/kyutai-labs/pocket-tts/releases/download/v4.0.2/$name"
    printf '%s  %s\n' "$sha" "$name.part" | sha256sum -c -
    mv "$name.part" "$name"
fi
tar xzf "$name"
echo "The first run downloads the voice, which can take a few minutes."
exec python3 -I - "$PWD" <<'PY'
import os, pathlib, subprocess, sys, time, urllib.parse, urllib.request, wave

here = pathlib.Path(sys.argv[1])
program = next(p for p in here.glob("pocket-tts*/pocket-tts") if p.is_file())
url = "http://127.0.0.1:18126"
RATE = 48000  # Bytes a second: 24 kHz, 16-bit, mono.
answers = [
    "The capital of Japan is Tokyo. About fourteen million people live in the city itself.",
    "It's 47 degrees and cloudy right now. Expect light rain after 3:30 PM, "
    "with a high of 52 and a 70% chance of showers tonight.",
    "Okay, the bedroom lights are off. Did you want me to get the hallway too?",
]


def say(text):
    """Return the sound, and when each piece arrived with the seconds of sound so far."""
    start = time.monotonic()
    form = urllib.parse.urlencode({"text": text, "voice_url": "eve"}).encode()
    data, pieces = b"", []
    with urllib.request.urlopen(url + "/tts", form, timeout=120) as r:
        while chunk := r.read1(65536):
            data += chunk
            at = data.find(b"data") + 8
            if at > 7 and len(data) > at:
                pieces.append((time.monotonic() - start, (len(data) - at) / RATE))
    if not pieces:
        sys.exit("Pocket TTS sent no sound.")
    return data[data.find(b"data") + 8:], pieces


def measure(label, pieces):
    """Return the first sound, longest gap and speed. Describe any gap you could hear."""
    first = pieces[0][0]
    gap, where = 0.0, ""
    for (before, have), (now, more) in zip(pieces, pieces[1:]):
        if now - first - have > gap:
            gap = now - first - have
            where = f"at {have:.2f} s, after waiting {now - before:.2f} s for {more - have:.2f} s of sound"
    if gap > .05:
        print(f"    gap of {gap:.2f} s {where} ({label})")
    return first, gap, pieces[-1][1], pieces[-1][0]


def test(label, *options, threads=None):
    env = {**os.environ, "HF_HOME": str(here / "models"), "HF_HUB_DISABLE_TELEMETRY": "1"}
    if threads:
        env["RAYON_NUM_THREADS"] = threads
    with open(here / "server.log", "ab") as log:
        log.write(f"\n=== {label}\n".encode())
        log.flush()
        server = subprocess.Popen(
            [program, "serve", "--host", "127.0.0.1", "--port", "18126", *options], stdout=log, stderr=log, env=env)
        busy = []
        try:
            end = time.monotonic() + 900
            while True:
                if server.poll() is not None or time.monotonic() > end:
                    sys.exit(f"Pocket TTS didn't start. See {here / 'server.log'}")
                try:
                    urllib.request.urlopen(url + "/health", timeout=2).close()
                    break
                except OSError:
                    time.sleep(.2)
            say("Hello.")  # Loads the voice.
            for load in (0, 2):
                # Two busy cores stand in for Whisper and the rest of Venus.
                busy = [subprocess.Popen([sys.executable, "-c", "while True: pass"]) for _ in range(load)]
                state = "busy" if load else "idle"
                made = [say(text) for _ in range(2) for text in answers]
                seen = [measure(f"{label}, {state}, answer {i % 3 + 1}, try {i // 3 + 1}", m[1])
                        for i, m in enumerate(made)]
                print(f"{label:17} {state}: {sum(s[2] for s in seen) / sum(s[3] for s in seen):.2f}x playing speed, "
                      f"first sound {min(s[0] for s in seen):.2f}-{max(s[0] for s in seen):.2f} s, "
                      f"longest gap {max(s[1] for s in seen):.2f} s", flush=True)
                if not load:
                    with wave.open(str(here / f"{label.replace(' ', '-')}.wav"), "wb") as w:
                        w.setnchannels(1)
                        w.setsampwidth(2)
                        w.setframerate(24000)
                        w.writeframes(b"".join(m[0] for m in made[:3]))
            status = pathlib.Path(f"/proc/{server.pid}/status").read_text()
        finally:
            for b in (*busy, server):
                b.kill()
                b.wait()
    memory = next(int(line.split()[1]) // 1024 for line in status.splitlines() if line.startswith("VmHWM"))
    print(f"{'':17} memory {memory} MB, {heat()}", flush=True)


def heat():
    try:
        return f"{int(pathlib.Path('/sys/class/thermal/thermal_zone0/temp').read_text()) / 1000:.0f} C"
    except OSError:
        return "temperature unknown"


print("\n--- Send back everything below ---")
try:
    print(pathlib.Path("/proc/device-tree/model").read_text().strip("\0"))
except OSError:
    print("Not a Pi")
print(next(line for line in open("/proc/meminfo") if line.startswith("MemTotal")).strip())
print("Other programs before the test: load", os.getloadavg()[0])
test("smaller", "--quantize")  # As tested first, on every core.
test("smaller 1 thread", "--quantize", threads="1")
test("smaller 2 threads", "--quantize", threads="2")
test("normal 1 thread", threads="1")
test("18m 1 thread", "--language", "english_18m_2026-10", threads="1")  # Only if the Pi is too slow for the others.
PY
