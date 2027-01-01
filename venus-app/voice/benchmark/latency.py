"""Time every step between the end of a spoken question and Venus's first word.

    PYTHONPATH=voice .venv/bin/python -B -m benchmark.latency --save pi.jsonl
    PYTHONPATH=voice .venv/bin/python -B -m benchmark.latency --report data/latency.jsonl

The first asks 10 questions aloud, without a mic or speaker. Everything between is
real: when Voice decides you've finished, Whisper, Core, Gemini and Eve. The lights
and board are pretend. The second sums up real use, which Core saves by itself.
Run both in the folder that has warm and venus-core.
"""

import argparse
from array import array
from concurrent.futures import ThreadPoolExecutor
from contextlib import closing, contextmanager, nullcontext
import json
import os
from pathlib import Path
import platform
import secrets
from statistics import mean, median
import subprocess
import sys
import tempfile
from time import monotonic, sleep, strftime
from urllib.parse import urlencode
from urllib.request import urlopen

from benchmark.score import words
from main import PERIOD_MS, SAMPLES, STEREO

EVE = "http://127.0.0.1:18116"  # Core's own server for her.
PI_SPEED = 2.42  # Seconds of sound she makes each second on a Pi 5, as Jace measured.
PORT = 18199  # Beside a Core that is already running.
QUESTIONS = (
    "What is the capital of Australia?",
    "Why is the sky blue?",
    "How long should I boil an egg?",
    "What is fifteen percent of eighty dollars?",
    "Tell me a short joke.",
    "How many ounces are in a cup?",
    "Who painted the Mona Lisa?",
    "What should I cook with chicken and rice?",
    "How far away is the moon?",
    "Turn on the bedroom light.",
)
# Eve says these whole, then a second of silence goes in where the bar is.
PAUSES = (
    "Turn on the | bedroom light.", "Set a timer for | ten minutes.", "What's the weather | in San Francisco?",
    "Remind me to | call the dentist tomorrow.", "How long should I | boil an egg?", "What is the capital | of Australia?",
    "Can you | tell me a short joke?", "Who painted | the Mona Lisa?", "What should I cook with | chicken and rice?",
    "Turn off the lights | and lock the front door.", "Turn off the | living room light.", "Play some jazz | in the living room.",
    "How many ounces are | in a cup?", "How far away | is the moon?", "Set the lights to | fifty percent.",
    "Add milk and | eggs to my shopping list.", "Tell me about the | history of Rome.", "What time is it | in Tokyo?",
    "Put the word | dinner on the board.", "Why is | the sky blue?",
)
# Each step starts where the one before it ends, so a question's steps add up to its wait.
STEPS = (
    ("pause", "Silence after your last word, until Whisper starts, or Gemini has the words and you've finished"),
    ("whisper", "Whisper turns the question into text, and Voice is sure you've finished (Gemini: done already)"),
    ("to_core", "Voice notices the text and sends it to Core"),
    ("before_gemini", "Core checks for things it can do itself"),
    ("connect", "Gemini: open the connection and send the question"),
    ("gemini", "Gemini: wait for the answer to start coming back"),
    ("rest", "Gemini: the rest of the answer, and any second round"),
    ("eve_start", "Eve starts making sound"),
    ("eve_word", "Eve gets through her opening silence to the first word"),
    ("to_voice", "The sound goes from Core to Voice"),
    ("player", "The player collects enough sound to start"),
    ("quiet", "Silence that plays before the first word"),
)


def steps(record):
    """Split one saved question into STEPS, in milliseconds. None if it wasn't spoken."""
    voice, core = record.get("voice") or {}, {}
    for s in record["core"]:
        core.setdefault(s["step"], s["ms"])  # The first of each.
    needed = ("core", "text", "whisper", "sound", "playing", "word")
    if any(k not in voice for k in needed) or "eve 1 first word" not in core:
        return None
    start = voice["core"]
    if "answer" in voice:
        # The computer's clock can jump. Voice's own timer says Core had the question
        # after it was sent and early enough for what came back.
        start = max(voice["text"], min(start, voice["answer"] - core["answer ready"],
                                       voice["sound"] - core["eve 1 first word"]))
    at = lambda name: start + core[name] if name in core else None
    spoke = voice.get("spoke", -voice.get("pause", 0))
    ready = at("answer ready")
    asked = at("gemini 1 asked")
    if asked is None:  # Core answered by itself.
        asked = sent = first = ready
    else:
        sent = at("gemini 1 sent") or asked
        first = at("gemini 1 first byte") or ready
    marks = [spoke, -voice.get("head_start", 0), voice.get("ready", voice["whisper"]), start, asked, sent, first, ready,
             at("eve 1 first sound"), at("eve 1 first word"), voice["sound"], voice["playing"], voice["word"]]
    out = {name: b - a for (name, _), a, b in zip(STEPS, marks, marks[1:])}
    out["total"] = voice["word"] - spoke
    out["live"] = "live" in voice
    out["gap"] = voice.get("gap", 0)
    out["asked_gemini"] = "gemini 1 asked" in core
    names = [s["step"] for s in record["core"] if s["step"].startswith("gemini")]
    answers = [i for i, n in enumerate(names) if n.endswith("answered")]
    asks = [i for i, n in enumerate(names) if n.endswith("asked")]
    out["again"] = bool(answers) and asks[-1] > answers[0]  # Its first answer wasn't enough.
    out["backup"] = any(b < (answers or [len(names)])[0] for b in asks[1:])  # It was slow.
    out["new_connection"] = "gemini 1 connected (new)" in core
    return out


def high(values):
    """The value nine out of ten stay under."""
    return sorted(values)[max(0, -(-9 * len(values) // 10) - 1)]


def table(rows):
    lines = ["| Step | Average | Middle | 9 in 10 under | Slowest |", "|---|--:|--:|--:|--:|"]
    for name, words in (*STEPS, ("total", "**Your last word to her first word**")):
        v = [r[name] for r in rows]
        lines.append(f"| {words} | " + " | ".join(f"{x / 1000:.2f}" for x in (mean(v), median(v), high(v), max(v))) + " |")
    return "\n".join(lines)


def split(phrase, hear):
    """Eve says it whole. Returns the sound on each side of the bar, or None if it can't be found."""
    before = words(phrase.split("|")[0])
    clip, _ = say(phrase.replace("| ", ""))
    level = {i: sum(abs(s) for s in clip[i:i + 320]) for i in range(1600, len(clip) - 1600, 160)}
    middle = len(clip) * phrase.index("|") // len(phrase)
    low = [i for i in level if level[i] == min(level.get(j, level[i]) for j in range(i - 480, i + 481, 160))]
    for i in sorted(low, key=lambda i: abs(i - middle))[:16]:
        cut = i + 160
        if words(hear(clip[:cut].tobytes() + bytes(6400))) == before:
            return clip[:cut], clip[cut:]
    return None


def cut_short(sides, session, turns, block):
    """Whether a second of silence between them ends the request early."""
    clip = sides[0] + array("h", bytes(2 * 16000)) + sides[1]
    session.detector.now = True
    clip = array("h", bytes(2 * 4800)) + clip + array("h", bytes(2 * 28800))
    began, n = monotonic(), 0
    while n < len(clip) and not turns:
        part = clip[n:n + 16 * block]
        n += len(part)
        sleep(max(0, began + n / 16000 - monotonic()))
        for frame in session.buffer.feed(array("h", [s for s in part for _ in (0, 1)]).tobytes()):
            session.feed(frame)
    return n < len(clip) - 28800


def report(records):
    abouts = [r["about"] for r in records if "about" in r]
    pauses = [r["cut_short"] for r in records if "cut_short" in r]
    records = [r for r in records if "core" in r]
    rows = [r for r in map(steps, records) if r]
    out = [f"{a['date']}, {a['machine']}. The mic delivers {a['mic_block_ms']} ms at a time. "
           f"{a.get('ending', 'A 0.7 s silence')} ends a question. "
           f"Eve makes {a['eve_speed']} s of sound a second (a Pi 5 makes {PI_SPEED}).\n" for a in abouts]
    for title, some in (("Answered by Gemini", [r for r in rows if r["asked_gemini"]]),
                        ("Done by Core itself", [r for r in rows if not r["asked_gemini"]])):
        if some:
            gaps = [r["gap"] for r in some if r["gap"] > 0]
            out += [f"### {title}: {len(some)} questions, in seconds", "", table(some), "",
                    f"Answers with a gap in the sound: {len(gaps)} of {len(some)}"
                    + (f", the longest {max(gaps) / 1000:.2f} s." if gaps else ".")
                    + f" Heard live by Gemini: {sum(r['live'] for r in some)}."
                    + (f" New connections to Gemini: {sum(r['new_connection'] for r in some)}."
                       f" Too slow, so a backup was asked too: {sum(r['backup'] for r in some)}."
                       f" Needed a second round: {sum(r['again'] for r in some)}."
                       if some[0]["asked_gemini"] else ""), ""]
    if pauses:
        out += [f"Cut off by a one-second pause mid-sentence: {sum(pauses)} of {len(pauses)}.", ""]
    skipped = len(records) - len(rows)
    if skipped:
        out.append(f"Left out {skipped} without spoken timings.")
    return "\n".join(out)


def read(path):
    return [json.loads(line) for line in path.read_text().splitlines() if line]


class Player:
    """In place of aplay. Heard works out the timing, so nothing has to play."""

    failed = False

    def __init__(self):
        self.over = False

    def feed(self, pcm):
        pass

    def finish(self):
        self.over = True

    stop = finish

    def done(self):
        return self.over


class Wake:
    """In place of the wake word. Fires once when told to."""

    now = False

    def feed(self, frame, armed):
        woke, self.now = self.now and armed, self.now and not armed
        return woke

    def reset(self):
        pass

    gap = reset


def say(text):
    """Eve asks the question. Returns 16 kHz mono that ends with the last word, and her speed."""
    began = monotonic()
    with urlopen(EVE + "/tts", urlencode({"text": text}).encode(), timeout=60) as reply:
        wav = reply.read()
    took = monotonic() - began
    x = array("h", wav[wav.index(b"data") + 8:][: (len(wav) - wav.index(b"data") - 8) // 2 * 2])
    out = array("h")
    for i in range(0, len(x) - 2, 3):  # 24 kHz to 16 kHz.
        out.append(x[i])
        out.append((x[i + 1] + x[i + 2]) // 2)
    loud = [i for i, s in enumerate(out) if abs(s) > 600]
    return out[max(0, loud[0] - 1600):loud[-1] + 1], len(x) / 24000 / took


@contextmanager
def core(program, speech, saved, ears="whisper"):
    token = secrets.token_hex(32)
    os.environ |= {"VENUS_VOICE_TOKEN": token, "VENUS_CORE_WS": f"ws://127.0.0.1:{PORT}/ws/voice"}
    # Nothing real: no saved timers, other devices, or Home Assistant.
    real = ("VENUS_DATA_DIR", "STATE_DIRECTORY", "VENUS_WEB_ADDR", "VENUS_HOME_URL", "VENUS_HOME_TOKEN_FILE", "VENUS_LOCAL_VOICE")
    env = {k: v for k, v in os.environ.items() if k not in real} | {"VENUS_LISTEN_ADDR": f"127.0.0.1:{PORT}", "VENUS_LOCAL_SPEECH_DIR": str(speech),
                        "VENUS_SPEECH": "local", "VENUS_EARS": ears, "VENUS_LATENCY_FILE": str(saved)}
    with subprocess.Popen([str(program.resolve()), "--demo"], env=env, stderr=subprocess.DEVNULL) as child:
        try:
            for url in (f"http://127.0.0.1:{PORT}/health", EVE + "/health"):
                end = monotonic() + 60
                while True:
                    try:
                        urlopen(url, timeout=1).close()
                        break
                    except OSError:
                        if monotonic() > end or child.poll() is not None:
                            raise RuntimeError(f"No answer from {url}") from None
                        sleep(0.2)
            yield
        finally:
            child.terminate()


def ask(session, hands, clip, block):
    """Speak one question in real time, in blocks like the mic's. Returns its last word's time."""
    quiet = bytes(STEREO.size)
    lead = 50  # Frames before the question.
    clip = clip + array("h", bytes(2 * (-len(clip) % SAMPLES)))
    frames = [clip[i:i + SAMPLES] for i in range(0, len(clip), SAMPLES)]
    session.detector.now = True
    began = monotonic()
    ended = began + (lead + len(frames)) / 100
    done, n = hands.transcripts, 0
    while True:
        n += block
        sleep(max(0, began + n / 1000 - monotonic()))
        for i in range((n - block) // 10, n // 10):
            stereo = quiet
            if 0 <= i - lead < len(frames):
                stereo = array("h", [s for s in frames[i - lead] for _ in (0, 1)]).tobytes()
            for frame in session.buffer.feed(stereo):
                hands.feed(session, frame)
        if session.state == "IDLE" and n > 1000 * (ended - began):
            return ended if hands.transcripts > done else None
        if monotonic() > ended + 60:
            raise TimeoutError("No answer within a minute")


def run(args, saved):
    from benchmark.handsfree import HandsFree
    from benchmark.tune import recognize, resident
    from core_link import connected
    import pause
    from session import Conversation
    from voice_config import default_config, settings

    config = settings(default_config())
    ear = None if args.timer else pause.judge()
    if ear is None and not args.timer:
        raise RuntimeError("Run voice/get-turn.sh first, or add --timer")
    with (closing(ear) if ear else nullcontext(), core(args.core, args.speech, saved, args.ears), ThreadPoolExecutor(1) as pool, resident() as whisper,
          connected("gemini", spoken=True) as link):
        say(QUESTIONS[0])  # Loads her.
        clips, speeds = zip(*map(say, QUESTIONS))
        hands = HandsFree(lambda pcm: pool.submit(recognize, whisper, pcm, "medium", 4, alarm=False),
                          link.channel, Player, patience=70)
        if args.ears == "google":
            if not link.channel.listens:
                raise RuntimeError("Core can't listen with Gemini. Check the key.")
            hands.listen(ear)
        session = Conversation(config, Wake(), hands.submit, lambda *_: None, judge=ear, guess=hands.guess, live=hands.live)
        ask(session, hands, clips[0], args.mic_block)  # Loads everything. Not counted.
        spoke = {}
        for _ in range(args.rounds):
            for clip in clips:
                sleep(0.3)
                ended = ask(session, hands, clip, args.mic_block)
                if ended is not None:
                    spoke[hands.times["began"]] = round(1000 * (ended - hands.stopped), 1)
        sleep(0.2)
        cuts = []
        for phrase in PAUSES:
            sides = split(phrase, lambda pcm: recognize(whisper, pcm, "medium", 4, alarm=False)[0])
            if sides is None:
                print(f"Couldn't split: {phrase}", flush=True)
                continue
            turns = []
            if hands.live:
                hands.live.said = lambda *turn: turns.append(turn)
            session = Conversation(config, Wake(), lambda *turn: turns.append(turn), lambda *_: None, judge=ear,
                                   guess=HandsFree(hands.decode, link.channel).guess, live=hands.live)
            cuts.append({"pause": phrase, "cut_short": cut_short(sides, session, turns, args.mic_block)})
            session.cancel("done")
        if hands.live:
            hands.live.close()
    records = [r for r in read(saved) if (r.get("voice") or {}).get("began") in spoke]
    for r in records:
        r["voice"]["spoke"] = spoke[r["voice"]["began"]]
    if len(records) != args.rounds * len(clips):
        print(f"Only {len(records)} of {args.rounds * len(clips)} questions were timed.", file=sys.stderr)
    about = {"date": strftime("%Y-%m-%d"), "machine": platform.machine(), "mic_block_ms": args.mic_block,
             "ending": "Smart Turn" if ear else "A 0.7 s silence", "ears": args.ears,
             "eve_speed": round(mean(speeds), 2)}
    return [{"about": about}, *records, *cuts]


def main():
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("--report", type=Path, help="only sum up a saved file")
    parser.add_argument("--core", type=Path, default=Path("venus-core"), help="the Core program")
    parser.add_argument("--speech", type=Path, default=Path("build/speech"), help="the folder get-voice.sh made")
    parser.add_argument("--rounds", type=int, default=2)
    parser.add_argument("--mic-block", type=int, default=PERIOD_MS, help="ms of sound the mic delivers at a time")
    parser.add_argument("--timer", action="store_true", help="end questions by the silence timer alone. Needs --ears whisper")
    parser.add_argument("--ears", choices=("google", "whisper"), default="google", help="who turns the sound into words")
    parser.add_argument("--save", type=Path, help="keep every timing here")
    args = parser.parse_args()
    if args.report:
        print(report(read(args.report)))
        return
    if args.timer and args.ears != "whisper":
        parser.error("--timer needs --ears whisper")
    for path in (args.core, args.speech):
        if not path.exists():
            parser.error(f"There is no {path}")
    if not os.getenv("VENUS_GEMINI_KEY_FILE"):
        parser.error("Set VENUS_GEMINI_KEY_FILE, or the answers are made up")
    with tempfile.TemporaryDirectory() as folder:
        records = run(args, Path(folder, "latency.jsonl"))
    if args.save:
        args.save.write_text("".join(json.dumps(r) + "\n" for r in records))
    print("\n" + report(records))


if __name__ == "__main__":
    main()
