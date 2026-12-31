#!/usr/bin/env bash
# Can this Raspberry Pi speak with Pocket TTS's Eve without gaps? Needs no keys,
# speaker or sudo. Downloads about 250 MB into ~/venus-voice-test and changes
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
    """Return the sound, the wait for it, the longest gap in playing it, and the total time."""
    start = time.monotonic()
    form = urllib.parse.urlencode({"text": text, "voice_url": "eve"}).encode()
    data, first, gap = b"", None, 0.0
    with urllib.request.urlopen(url + "/tts", form, timeout=120) as r:
        while chunk := r.read1(65536):
            now = time.monotonic() - start
            at = data.find(b"data") + 8
            have = len(data) - at if at > 7 else 0
            data += chunk
            if have > 0:
                gap = max(gap, now - first - have / RATE)
            elif b"data" in data and len(data) > data.find(b"data") + 8:
                first = now
    if first is None:
        sys.exit("Pocket TTS sent no sound.")
    return data[data.find(b"data") + 8:], first, gap, time.monotonic() - start


def test(label, *options):
    with open(here / "server.log", "ab") as log:
        server = subprocess.Popen(
            [program, "serve", "--host", "127.0.0.1", "--port", "18126", *options], stdout=log, stderr=log,
            env={**os.environ, "HF_HOME": str(here / "models"), "HF_HUB_DISABLE_TELEMETRY": "1"})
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
            made = [say(text) for text in answers]
            status = pathlib.Path(f"/proc/{server.pid}/status").read_text()
        finally:
            server.kill()
            server.wait()
    memory = next(int(line.split()[1]) // 1024 for line in status.splitlines() if line.startswith("VmHWM"))
    speed = sum(len(m[0]) for m in made) / RATE / sum(m[3] for m in made)
    print(f"{label}: {speed:.2f}x playing speed, first sound {max(m[1] for m in made):.2f} s, "
          f"longest gap {max(m[2] for m in made):.2f} s, memory {memory} MB", flush=True)
    with wave.open(str(here / f"{label}.wav"), "wb") as w:
        w.setnchannels(1)
        w.setsampwidth(2)
        w.setframerate(24000)
        w.writeframes(b"".join(m[0] for m in made))


print("\n--- Send back everything below ---")
try:
    print(pathlib.Path("/proc/device-tree/model").read_text().strip("\0"))
except OSError:
    print("Not a Pi")
print(next(line for line in open("/proc/meminfo") if line.startswith("MemTotal")).strip())
test("normal")
test("smaller", "--quantize")
try:
    print(f"Temperature: {int(pathlib.Path('/sys/class/thermal/thermal_zone0/temp').read_text()) / 1000:.0f} C")
except OSError:
    pass
PY
