"""Time the virtual home from the end of a spoken question to Venus's first word,
with Google's live transcription and with Whisper.

    cd voice && python -m benchmark.listen --core ../build/venus-core --save listen.jsonl

It plays the same recordings to Core the way the web page does, without a mic or
speaker. Everything between is real, and so are the page's rules, such as holding an
answer until 1.6 s after your last word. The room, music and TV are always pretend.
Needs the virtual home's setup, and the warm program to prepare the pauses.
"""

import argparse
from array import array
from concurrent.futures import ThreadPoolExecutor
from contextlib import contextmanager
from http.client import HTTPConnection
import json
import os
from pathlib import Path
import platform
from statistics import mean, median
import subprocess
import tempfile
from threading import Event, Thread
from time import monotonic, sleep, strftime

from websockets.exceptions import ConnectionClosed
from websockets.sync.client import connect

from benchmark.latency import PAUSES, QUESTIONS, high, say, split
from benchmark.score import words
from playback import LOUD

PORTS = {"google": 18201, "whisper": 18202}
LIGHT = "Turn on the living room lights."  # Core does this by itself. The pretend home has no bedroom.
QUESTIONS = (*QUESTIONS[:-1], LIGHT)
FRAME = 512  # 32 ms, as room.js sends.
SETTLED = 1.6  # room.js: no answer sooner than this after the last word.
AHEAD = .12  # room.js: sound is scheduled this far ahead.
STEPS = (
    ("decide", "Venus has your words and is sure you've finished"),
    ("answer", "The answer is ready to say"),
    ("eve", "Eve makes her first word"),
    ("held", "Held back, in case you add something"),
    ("play", "The speaker starts, and silence before the first word"),
)


def same(heard, said):
    """Whether the words match, however numbers are written."""
    def plain(text):
        text = text.casefold().replace("$80", "eighty dollars").replace("15%", "fifteen percent")
        return ["ten" if w == "10" else w for w in words(text)]
    return plain(heard) == plain(said)


class Home:
    """Core's virtual home with one way of listening, and the page's side of it."""

    def __init__(self, ears):
        self.ears, self.port = ears, PORTS[ears]
        self.cookie = None

    def call(self, method, path, body=None):
        c = HTTPConnection("127.0.0.1", self.port, timeout=70)
        headers = {"Origin": f"http://127.0.0.1:{self.port}", "Content-Type": "application/json"}
        if self.cookie:
            headers["Cookie"] = self.cookie
        c.request(method, path, None if body is None else json.dumps(body), headers)
        return c.getresponse()

    def begin(self):
        end = monotonic() + 60
        while True:
            try:
                reply = self.call("GET", "/api/state")
                break
            except OSError:
                if monotonic() > end:
                    raise
                sleep(.2)
        self.cookie = reply.getheader("Set-Cookie").split(";")[0]
        state = json.loads(reply.read())
        want = {"google": "Google", "whisper": "Whisper"}[self.ears]
        if state.get("hears") != want or not state["turns"] or not state["mouth"]:
            raise RuntimeError(f"Set up first: hears={state.get('hears')}, Smart Turn={state['turns']}, voice={state['mouth']}")

    def listen(self, clip, until, tail=60):
        """Play clip in real time, then silence. until(events) ends it early.

        Returns when the clip ended, and (time, message) for all Core said.
        """
        clip = clip + array("h", bytes(2 * (-len(clip) % FRAME)))
        frames = [clip[i:i + FRAME] for i in range(0, len(clip), FRAME)]
        levels = [(sum(s * s for s in f) / FRAME) ** .5 / 32768 for f in frames]
        heard = next(i for i in range(4, len(frames)) if sum(v > .012 for v in levels[max(0, i - 5):i + 1]) >= 4)
        events, over = [], Event()
        began = monotonic()
        ended = began + len(clip) / 16000
        sleep((heard + 1) * FRAME / 16000)
        with connect(f"ws://127.0.0.1:{self.port}/api/listen", origin=f"http://127.0.0.1:{self.port}",
                     additional_headers={"Cookie": self.cookie}) as ws:
            def read():
                try:
                    for m in ws:
                        events.append((monotonic(), json.loads(m)))
                except ConnectionClosed:
                    pass
                over.set()
            Thread(target=read, daemon=True).start()
            n = 0
            try:
                while not over.is_set() and not until(events) and monotonic() < ended + tail:
                    while n * FRAME / 16000 <= monotonic() - began - FRAME / 16000:
                        ws.send((frames[n] if n < len(frames) else array("h", bytes(2 * FRAME))).tobytes())
                        n += 1
                    sleep(.004)
            except ConnectionClosed:
                pass
        return ended, events

    def reply(self, text, last, going):
        """Ask, and speak the start of the answer. Returns its times and the longest gap."""
        reply = self.call("POST", "/api/ask", {"text": text, "stream": True, "spoken": True, "first": ""})
        first = json.loads(reply.readline())
        ready, more = monotonic(), "early" in first
        if "error" in first:
            raise RuntimeError(first["error"])
        said = first["early"] if more else first["exchange"]["answer"]
        sound, arrived, end, word, made, gap = self.call("POST", "/api/say", {"text": said}), 0, None, None, None, 0
        if sound.status != 200:
            raise RuntimeError("Eve couldn't say it")
        odd = b""
        while data := sound.read1(65536):
            now = monotonic()
            data = odd + data
            odd = data[len(data) // 2 * 2:]
            pcm = array("h", data[:len(data) // 2 * 2])
            at = max(now, last + SETTLED) + AHEAD
            if end is not None:
                gap = max(gap, at - end)
                at = max(at, end)
            if word is None:
                loud = next((i for i, s in enumerate(pcm) if abs(s) > LOUD), None)
                if loud is not None:
                    made, word = now, at + loud / 16000
                    going.set()  # Speaking, so the page stops listening.
            end = at + len(pcm) / 16000
            arrived += len(pcm)
        if more:
            reply.read()
        sleep(max(0, min(end - monotonic(), 1)))  # No need to hear all of it.
        return ready, made, word, gap, more

    def question(self, text, clip):
        """One whole question. Returns its steps in seconds."""
        spoke, job = Event(), {}
        with ThreadPoolExecutor(1) as pool:
            def until(events):
                if not job:
                    for at, m in list(events):
                        if "text" in m:
                            job.update(at=at, m=m, done=pool.submit(self.reply, m["text"], at - m["ago"] / 1000, spoke))
                return spoke.is_set() or "done" in job and job["done"].done()
            ended, events = self.listen(clip, until)
            if not job:
                return {"question": text, "failed": str(events[-1:])}
            ready, made, word, gap, more = job["done"].result()
        last = job["at"] - job["m"]["ago"] / 1000
        free = max(made, last + SETTLED)
        return {"question": text, "ears": self.ears, "by": job["m"]["by"], "heard": job["m"]["text"],
                "right": same(job["m"]["text"], text), "added": any("whole" in m for _, m in events),
                "early": job["at"] < ended, "gap": max(0, gap), "more": more,
                "decide": job["at"] - ended, "answer": ready - job["at"], "eve": made - ready,
                "held": free - made, "play": word - free, "total": word - ended}

    def pause(self, phrase, sides):
        """Whether a second of silence in the middle ends the request, and if the rest still got through."""
        clip = sides[0] + array("h", bytes(2 * 16000)) + sides[1]
        ended, events = self.listen(clip, lambda e: any("done" in m or "error" in m for _, m in e), tail=6)
        first = next(((at, m) for at, m in events if "text" in m), None)
        final = [m.get("whole") or m.get("text") for _, m in events if "whole" in m or "text" in m]
        return {"pause": phrase, "ears": self.ears, "by": first and first[1]["by"], "cut_short": bool(first) and first[0] < ended,
                "heard": final, "right": bool(final) and same(final[-1], phrase.replace("|", ""))}


@contextmanager
def homes(program, folder):
    """A Core for each, with nothing real: no saved reminders, Spotify, TV or Home Assistant."""
    keep = {k: v for k, v in os.environ.items() if not k.startswith("VENUS_") or k.startswith("VENUS_GEMINI_")}
    for name in ("SEARCH_KEY_FILE", "ELEVENLABS_KEY_FILE", "ELEVENLABS_BACKUP_KEY_FILE", "DEEPGRAM_KEY_FILE", "SOLOIST_KEY_FILE",
                 "YOUTUBE_KEY_FILE", "SPOTIFY_ID_FILE", "SPOTIFY_SECRET_FILE", "HOME_URL", "HOME_TOKEN_FILE", "TV", "LATENCY_FILE"):
        keep["VENUS_" + name] = ""
    children, out = [], []
    try:
        for ears, port in PORTS.items():
            data = Path(folder, ears)
            data.mkdir()
            env = keep | {"VENUS_LISTEN_ADDR": f"127.0.0.1:{port}", "VENUS_EARS": ears, "VENUS_SPEECH": "local", "VENUS_DATA_DIR": str(data)}
            children.append(subprocess.Popen([str(program.resolve()), "--virtual"], env=env, cwd=program.resolve().parents[1] / "core"))
            out.append(Home(ears))
            out[-1].begin()  # One at a time, because both prepare the same voice file.
        yield out
    finally:
        for c in children:
            c.terminate()
        for c in children:
            c.wait()


def table(rows):
    lines = ["| Step | Average | Middle | 9 in 10 under | Slowest |", "|---|--:|--:|--:|--:|"]
    for name, text in (*STEPS, ("total", "**Your last word to her first word**")):
        v = [r[name] for r in rows]
        lines.append(f"| {text} | " + " | ".join(f"{x:.2f}" for x in (mean(v), median(v), high(v), max(v))) + " |")
    return "\n".join(lines)


def report(records):
    out = [f"{a['date']}, {a['machine']}. Eve makes {a['eve_speed']} s of sound a second.\n" for a in (r["about"] for r in records if "about" in r)]
    for ears, title in (("google", "Gemini listens"), ("whisper", "Whisper listens")):
        mine = [r for r in records if r.get("ears") == ears]
        asked, cuts = [r for r in mine if "total" in r], [r for r in mine if "pause" in r]
        for name, some in ((f"{title}: questions", [r for r in asked if r["question"] != LIGHT]),
                           (f"{title}: the light", [r for r in asked if r["question"] == LIGHT])):
            if some:
                gaps = [r["gap"] for r in some if r["gap"] > .001]
                out += [f"### {name}, {len(some)} times, in seconds", "", table(some), "",
                        f"Every word right: {sum(r['right'] for r in some)} of {len(some)}. Ended too early: {sum(r['early'] for r in some)}."
                        f" Gaps in the sound: {len(gaps)}" + (f", the longest {max(gaps):.2f} s." if gaps else "."), ""]
        if cuts:
            cut = [r for r in cuts if r["cut_short"]]
            out += [f"{title}: passed on too early at a one-second pause mid-sentence: {len(cut)} of {len(cuts)}."
                    f" The rest still arrived in {sum(len(r['heard']) > 1 for r in cut)} of those.", ""]
        other = sum(r["by"] is not None and r["by"].lower() != ears for r in asked + cuts)
        if other:
            out += [f"Fell back to Whisper {other} times.", ""]
    failed = [r for r in records if "failed" in r]
    return "\n".join(out + [f"Not answered: {r['question']} {r['failed']}" for r in failed])


def run(args):
    from benchmark.tune import recognize, resident
    with tempfile.TemporaryDirectory() as folder, homes(args.core, folder) as both:
        say(QUESTIONS[0])  # Loads her.
        clips, speeds = zip(*map(say, QUESTIONS))
        with resident() as whisper:
            pauses = [(p, split(p, lambda pcm: recognize(whisper, pcm, "medium", 4, alarm=False)[0])) for p in PAUSES]
        for h in both:
            h.question(QUESTIONS[0], clips[0])  # Loads everything. Not counted.
        records = [{"about": {"date": strftime("%Y-%m-%d"), "machine": platform.machine(), "eve_speed": round(mean(speeds), 2)}}]
        for n in range(args.rounds):
            for i, (text, clip) in enumerate(zip(QUESTIONS, clips)):
                for h in both[::1 if (n + i) % 2 else -1]:  # Taking turns, so a slow minute at Google hits both.
                    sleep(.3)
                    records.append(h.question(text, clip) | {"ears": h.ears})
        # Nobody answers these, so both can listen at once.
        with ThreadPoolExecutor(2) as pool:
            for some in pool.map(lambda h: [h.pause(p, s) for p, s in pauses if s], both):
                records += some
    return records


def main():
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("--report", type=Path, help="only sum up a saved file")
    parser.add_argument("--core", type=Path, default=Path("../build/venus-core"), help="the Core program, in the build folder")
    parser.add_argument("--rounds", type=int, default=2)
    parser.add_argument("--save", type=Path, help="keep every timing here")
    args = parser.parse_args()
    if args.report:
        records = [json.loads(line) for line in args.report.read_text().splitlines()]
    else:
        records = run(args)
        if args.save:
            args.save.write_text("".join(json.dumps(r) + "\n" for r in records))
    print(report(records))


if __name__ == "__main__":
    main()
