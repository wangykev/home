"""Hear the same Venus answers from Fish Audio and ElevenLabs without knowing which is which.

Saves the audio and a listening page in recordings/ (ignored by Git). Nothing
here is used by live Voice or Core.
"""

import argparse
import base64
from concurrent.futures import ThreadPoolExecutor
from datetime import datetime
import html
import json
from pathlib import Path
import random
import sys
import threading
import time
import urllib.error
import urllib.parse
import urllib.request
import webbrowser

from websockets.exceptions import ConnectionClosed, WebSocketException
from websockets.sync.client import connect

HERE = Path(__file__).resolve().parent
KEYS = Path.home() / ".venus"
FISH = "https://api.fish.audio"
ELEVEN = "https://api.elevenlabs.io"
ELEVEN_WS = "wss://api.elevenlabs.io/v1/text-to-dialogue/stream-input"
AGENT = "tts-audition/1.0"
TIMEOUT = 120  # Fish's free model has taken 40 s to start.

# Made-up answers in the style Core gives. Numbers, names and times are the hard parts.
ANSWERS = [
    ("Quick fact", "The capital of Japan is Tokyo. About fourteen million people live in the city itself."),
    ("Weather", "It's 47 degrees and cloudy right now. Expect light rain after 3:30 PM, "
                "with a high of 52 and a 70% chance of showers tonight."),
    ("News", "The city council approved a $2.4 billion plan to extend the light rail line on Tuesday. "
             "Construction starts next spring, and the first new stations should open in 2031."),
    ("Lights", "Okay, the bedroom lights are off. Did you want me to get the hallway too?"),
    ("Bad news", "Sorry, I couldn't reach the board just now, so nothing changed. Want me to try again?"),
]


FISH_SLOTS = threading.Semaphore(5)  # Requests Fish allows at once.
ELEVEN_SLOTS = threading.Semaphore(1)  # One at a time keeps the waits fair.
LETTERS = "abcdefgh"


class SpeechError(Exception):
    pass


def read_key(name):
    path = KEYS / f"{name}.key"
    try:
        key = path.read_text(encoding="utf-8-sig").strip()
    except FileNotFoundError:
        return None
    if not key or len(key.split()) != 1:
        raise SpeechError(f"{path} must contain only the key.")
    return key


def http(url, headers, body=None):
    data = None if body is None else json.dumps(body).encode()
    if data:
        headers = {**headers, "Content-Type": "application/json"}
    request = urllib.request.Request(url, data, {**headers, "User-Agent": AGENT})
    try:
        return urllib.request.urlopen(request, timeout=TIMEOUT)
    except urllib.error.HTTPError as e:
        with e:
            detail = e.read(300).decode(errors="replace")
        raise SpeechError(f"HTTP {e.code}: {detail}") from None


def fish(key, text, voice, model):
    """Return MP3 bytes and seconds until the first audio, connection included."""
    headers = {"Authorization": f"Bearer {key}", "model": model}
    with FISH_SLOTS:
        start = time.perf_counter()
        with http(f"{FISH}/v1/tts", headers, {"text": text, "reference_id": voice, "format": "mp3"}) as r:
            audio = r.read(1)
            first = time.perf_counter() - start
            audio += r.read()
    if not audio:
        raise SpeechError("no audio came back")
    return audio, first


def eleven(key, text, voice, model):
    """The same for ElevenLabs. Its docs offer v4 Turbo only over this WebSocket."""
    query = urllib.parse.urlencode({"model_id": model, "output_format": "mp3_44100_128"})
    audio, first = b"", None
    with ELEVEN_SLOTS:
        start = time.perf_counter()
        with connect(f"{ELEVEN_WS}?{query}", additional_headers={"xi-api-key": key},
                     user_agent_header=AGENT, open_timeout=TIMEOUT, max_size=None) as ws:
            try:
                ws.send(json.dumps({"voices": [voice]}))
                ws.send(json.dumps({"inputs": [{"text": text, "voice_id": voice, "new_turn": False}]}))
                ws.send(json.dumps({"close_socket": True}))
            except ConnectionClosed:
                pass  # Refused early. The reason is still waiting to be read.
            while True:
                message = json.loads(ws.recv(timeout=TIMEOUT))
                if message.get("error"):
                    raise SpeechError(f"{message['error']}: {message.get('message', '')}")
                if message.get("audio"):
                    first = first or time.perf_counter() - start
                    audio += base64.b64decode(message["audio"])
                if message.get("is_final"):
                    break
    if not audio:
        raise SpeechError("no audio came back")
    return audio, first


def speak_all(service, answers):
    """Return one (audio, seconds) or None per answer, and print the first problem."""
    name, model, speak, key, voice = service
    problems = []

    def one(answer):
        if problems:
            return None  # A bad key or voice would fail every time.
        try:
            return speak(key, answer[1], voice, model)
        except (SpeechError, OSError, WebSocketException, ValueError) as e:
            problems.append(f'{name} failed at "{answer[0]}": {e}')
            return None

    # The free Fish model is slow to start but allows five requests at once.
    # The others go one at a time so their waits are fair to compare.
    with ThreadPoolExecutor(5 if model.endswith("-free") else 1) as pool:
        made = list(pool.map(one, answers))
    if problems:
        print(problems[0])
    return made


def list_voices(keys):
    if keys["fish"]:
        query = urllib.parse.urlencode({"language": "en", "sort_by": "score", "page_size": 20})
        with http(f"{FISH}/model?{query}", {"Authorization": f"Bearer {keys['fish']}"}) as r:
            print("\nFish Audio (--fish-voice)")
            for v in json.load(r)["items"]:
                print(f"  {v['_id']}  {v['title']}: {' '.join((v.get('description') or '').split())[:70]}")
    if keys["elevenlabs"]:
        query = urllib.parse.urlencode({"voice_type": "default", "page_size": 100})
        with http(f"{ELEVEN}/v2/voices?{query}", {"xi-api-key": keys["elevenlabs"]}) as r:
            print("\nElevenLabs (--eleven-voice)")
            for v in json.load(r)["voices"]:
                print(f"  {v['voice_id']}  {v['name']}: {' '.join((v.get('description') or '').split())[:70]}")


def page(rows):
    """Build the listening page. rows: (title, text, [(file, service), ...]) in playing order."""
    body = []
    for title, text, clips in rows:
        players = "".join(
            f'<div class="clip"><b>{letter}</b><audio controls preload="auto" src="{html.escape(file)}"></audio>'
            f'<span class="who" hidden>{html.escape(service)}</span></div>'
            for letter, (file, service) in zip(LETTERS.upper(), clips))
        body.append(f"<section><h2>{html.escape(title)}</h2><p>{html.escape(text)}</p>{players}</section>")
    return """<!doctype html><html lang="en"><meta charset="utf-8"><title>Which voice sounds real?</title>
<meta name="viewport" content="width=device-width">
<style>body{font:16px/1.5 system-ui;max-width:42rem;margin:2rem auto;padding:0 1rem;color-scheme:light dark}
h2{font-size:1.1rem;margin:2rem 0 0}p{margin:.25rem 0 .75rem}
.clip{display:flex;flex-wrap:wrap;gap:.75rem;align-items:center;margin:.5rem 0}button{font:inherit;padding:.5rem 1rem;margin:2rem 0}</style>
<h1>Which voice sounds real?</h1>
<p>The letters are shuffled for every answer. Note your favourite for each, then reveal.</p>
""" + "\n".join(body) + """
<button onclick="document.querySelectorAll('.who').forEach(e=>e.hidden=false)">Reveal</button></html>
"""


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--voices", action="store_true", help="list voices and their IDs, then stop")
    # Fish: Sarah. ElevenLabs: Jessica, since free accounts can use only its default voices.
    parser.add_argument("--fish-voice", nargs="+", default=["Sarah=933563129e564b19a115bedd57b7406a"],
                        metavar="[NAME=]ID", help="several compares only those Fish voices")
    parser.add_argument("--answers", nargs="+", type=int, choices=range(1, len(ANSWERS) + 1),
                        metavar="N", help="use only these of the five answers")
    parser.add_argument("--eleven-voice", nargs="+", default=["Jessica=cgSgspJ2msm6clMCkdW9"],
                        metavar="[NAME=]ID", help="several compares only those ElevenLabs voices")
    # Fish bills a misspelled model as s3-pro, so accept only these.
    parser.add_argument("--fish-model", default="s3-pro-free", choices=["s3-pro-free", "s3-pro"])
    parser.add_argument("--eleven-model", default="eleven_v4_turbo", choices=["eleven_v4_turbo", "eleven_v4"])
    args = parser.parse_args()
    if hasattr(sys.stdout, "reconfigure"):
        sys.stdout.reconfigure(errors="replace")  # Voice names can hold emoji Windows consoles cannot print.

    # Several voices from one service leave the other out, unless both have several.
    many = [len(args.fish_voice) > 1, len(args.eleven_voice) > 1]
    fish_voices = args.fish_voice if many[0] or not many[1] else []
    eleven_voices = args.eleven_voice if many[1] or not many[0] else []
    if len(fish_voices + eleven_voices) > len(LETTERS):
        parser.error(f"compare at most {len(LETTERS)} voices")
    answers = [ANSWERS[n - 1] for n in args.answers] if args.answers else ANSWERS

    try:
        keys = {name: read_key(name) for name in ("fish", "elevenlabs")}
        for name, key in keys.items():
            if not key:
                print(f"No {KEYS / (name + '.key')}, so skipping it.")
        if not any(keys.values()):
            return 1
        if args.voices:
            list_voices(keys)
            return 0
    except (SpeechError, OSError) as e:
        print(e)
        return 1

    services = []
    for name, speak, key, model, voices in (
            ("Fish Audio", fish, keys["fish"], args.fish_model, fish_voices),
            ("ElevenLabs", eleven, keys["elevenlabs"], args.eleven_model, eleven_voices)):
        for voice in voices if key else []:
            label, _, voice = voice.rpartition("=")
            services.append((f"{name} {label or voice}", model, speak, key, voice))
    if not services:
        print("No key for the voices you asked for.")
        return 1

    out = HERE / "recordings" / datetime.now().strftime("%Y%m%d-%H%M%S")
    out.mkdir(parents=True)
    print("Making the clips." + (" Fish's free model can take minutes." if fish_voices else ""))
    with ThreadPoolExecutor() as pool:
        results = list(pool.map(lambda service: speak_all(service, answers), services))
    rows = []
    for number, (title, text) in enumerate(answers, 1):
        made = [(clips[number - 1][0], f"{service[0]} {service[1]}")
                for service, clips in zip(services, results) if clips[number - 1]]
        random.shuffle(made)
        clips = []
        for letter, (audio, service) in zip(LETTERS, made):
            (out / f"{number}{letter}.mp3").write_bytes(audio)
            clips.append((f"{number}{letter}.mp3", service))
        if clips:
            rows.append((title, text, clips))
    if not rows:
        out.rmdir()
        return 1

    (out / "index.html").write_text(page(rows), encoding="utf-8")
    print("\nTypical wait before audio starts, from this computer:")
    for service, clips in zip(services, results):
        seconds = sorted(clip[1] for clip in clips if clip)
        if seconds:
            print(f"  {service[0]} {service[1]}: {seconds[len(seconds) // 2]:.2f} s")
    print(f"\nListen: {out / 'index.html'}")
    webbrowser.open((out / "index.html").as_uri())
    return 0 if all(all(clips) for clips in results) else 1


if __name__ == "__main__":
    sys.exit(main())
