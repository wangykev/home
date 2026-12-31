"""Today's silence timer against Silero + Smart Turn on the same audio.

Runs on a laptop mic or the Pi's ReSpeaker. Can also compare what Google live and
local Whisper heard. Not part of live Voice.

Say one complete request per turn, with any pauses you like. Both detectors
hear all of it, so one that stops listening before your last word cut you off.
Today's stops at the pause. The new one listens until the reply would start.
"""

import argparse
from contextlib import closing, nullcontext
from datetime import datetime
from pathlib import Path
import sys
from time import monotonic, sleep
import wave

import numpy as np

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE.parent))

from detect import FRAME_MS, RATE, Silero, SmartTurn, TurnDetector  # noqa: E402
from meter import SpeechDetector  # noqa: E402
from speech import PHRASES, Google, google_key, whisper, words  # noqa: E402
from voice_config import default_config, endpoint_settings  # noqa: E402

FRAME = RATE * FRAME_MS // 1000 * 2
RECORDINGS = HERE / "recordings"
WAIT_MS = 8000
LIMIT_MS = 30000


class Comparison:
    """Feed one spoken request to both detectors and note when each would end it."""

    def __init__(self, config, smart_turn, think_ms=800, **options):
        self.think = think_ms    # Stands in for Whisper and Gemini.
        self.old = SpeechDetector(config)
        self.new = TurnDetector(Silero(), smart_turn, **options)
        self.listener = Silero()  # Independent of either detector's decisions.
        self.elapsed = 0
        self.first = None         # First voice.
        self.began = None         # Clock time of the first sample.
        self.heard = self.loud_at = None  # Last voice at all, last at the speaker's level.
        self.power = self.loud = 0
        self.pending = b""
        self.quiet_ms = self.new.fallback_ms + think_ms + 400  # Nobody spoke, so the turn is over.
        self.old_end = self.new_end = self.ready = None
        self.old_started = False
        self.reason = None
        self.resumed = 0
        self.checks = []          # (elapsed ms, score, inference ms)

    def feed(self, frame):
        """Return the names of detectors that ended on this frame."""
        self.elapsed += FRAME_MS
        # ALSA delivers frames in bursts. The least delayed one gives the true start.
        start = monotonic() - self.elapsed / 1000
        self.began = start if self.began is None else min(self.began, start)
        self._listen(frame)
        ended = []
        if self.old_end is None:
            state, *_ = self.old.classify(frame)
            self.old_started |= self.old.activity.active
            if state == "END":
                self.old_end = self.elapsed
                ended.append("old")
        if self.new_end is None:
            before = len(self.new.checks)
            state = self.new.step(frame)
            for score, cost in self.new.checks[before:]:
                self.checks.append((self.elapsed, score, cost))
            if state != "READY":
                self.ready = None
            elif self.ready is None:
                # Inference overlaps the hold. Count whatever runs past it as delay.
                # A background voice can be READY without Smart Turn ever running.
                at, _, cost = self.checks[-1] if self.checks else (self.elapsed, 0, 0)
                self.ready = max(self.elapsed, at + round(cost))
            if self.ready is not None and self.elapsed >= self.ready + self.think:
                self.new_end = self.elapsed
                self.reason = self.new.reason
                self.resumed = self.new.resumed
                self.new.commit()
                ended.append("new")
        return ended

    def _listen(self, frame):
        self.pending += frame
        if len(self.pending) >= 1024:
            chunk = np.frombuffer(self.pending[:1024], "<i2").astype(np.float32) / 32768
            self.pending = self.pending[1024:]
            if self.listener(chunk) >= 0.5:
                self.heard = self.elapsed
                if self.first is None:
                    self.first = self.elapsed
                power = float(chunk @ chunk)
                if not self.loud or power >= 0.16 * self.power / self.loud:  # 8 dB
                    self.power += power
                    self.loud += 1
                    self.loud_at = self.elapsed

    @property
    def last_speech(self):
        """The speaker's last word. A quieter voice that runs on alone is a TV."""
        if self.heard is None or self.heard - self.loud_at < self.new.fallback_ms:
            return self.heard
        return self.loud_at

    @property
    def done(self):
        if self.last_speech is None:
            return self.elapsed >= WAIT_MS
        return self.elapsed - self.last_speech >= self.quiet_ms or self.elapsed >= LIMIT_MS

    def delays(self):
        """Reply start after the last word, or negative ms if it stopped listening first."""
        def after(end, think):
            if end is None or self.last_speech is None:
                return None
            late = end - self.last_speech
            return late if late < 0 else late + think
        return after(self.old_end, self.think), after(self.new_end, 0)


def verdict(delay, started=True):
    if delay is None:
        return "never ended" if started else "never heard speech"
    return f"CUT OFF {-delay / 1000:.1f}s before your last word" if delay < 0 else f"reply starts {delay} ms after your last word"


def report(result):
    old, new = result.delays()
    print(f"  Old  {verdict(old, result.old_started)}")
    note = f", you carried on {result.resumed}x" if result.resumed else ""
    print(f"  New  {verdict(new)}" + (f"  ({result.reason}{note})" if result.reason else ""))
    for at, score, cost in result.checks:
        print(f"         pause at {at / 1000:4.1f}s  finished {score:4.0%}  checked in {cost:.0f} ms")
    return old, new


def median(values):
    return f"{sorted(values)[len(values) // 2]:.0f} ms" if values else "n/a"


def summary(delays, heard=()):
    if len(delays) >= 2:
        print(f"\n{len(delays)} turns      cut off   median reply")
        for name, column in zip(("Old", "New"), zip(*delays)):
            good = [d for d in column if d is not None and d >= 0]
            print(f"  {name}         {sum(d is not None and d < 0 for d in column):>4}      {median(good):>8}")
    for name in ("Google", "Whisper"):
        results = [turn[name] for turn in heard if name in turn]
        if results:
            scored = [right for right, _ in results if right is not None]
            exact = f"{sum(scored)}/{len(scored)} exactly right   " if scored else ""
            print(f"  {name:8} {exact}median {median([ms for _, ms in results if ms is not None])}")


def transcripts(result, pcm, google, worker, phrase):
    """Print what each engine heard. Return {name: (exactly right, ms)}."""
    found = {}

    def show(name, text, ms, note):
        right = None if phrase is None else words(text) == words(phrase)
        mark = {None: "", True: "  ✓", False: "  ✗"}[right]
        print(f"  {name:8} {text or '[no text]'}{mark}   {note}")
        found[name] = right, ms

    if google:
        text = google.finish()
        if google.error:
            print(f"  Google   failed, not counted. {google.error}")
        else:
            settled = google.settled()
            ms = None if settled is None else max(0, (settled - result.began) * 1000 - result.last_speech)
            show("Google", text, ms, "" if ms is None else f"words ready {ms:.0f} ms after your last word")
    if worker:
        # Same margins as Voice: some history first, then the pause that ends a turn.
        clip = pcm[max(0, result.first - 500) * RATE // 500:(result.last_speech + 700) * RATE // 500]
        if len(clip) > 20 * RATE * 2:
            print("  Whisper  skipped, longer than 20 seconds")
        else:
            text, ms = whisper(worker, clip)
            show("Whisper", text, ms, f"took {ms:.0f} ms once you had finished")
    return found


def microphone(device):
    """Yield 10 ms frames until closed. Audio stays in RAM."""
    import sounddevice as sd
    with sd.RawInputStream(samplerate=RATE, channels=1, dtype="int16",
                           blocksize=FRAME // 2, device=device, latency="high") as stream:
        while True:
            data, overflowed = stream.read(FRAME // 2)
            if overflowed:
                print("\n  Audio dropped. Ignore this turn.")
            yield bytes(data)


def respeaker(audio):
    """Yield 10 ms frames from the array exactly as Voice captures them."""
    from main import CaptureBuffer, capture

    def gap():
        raise RuntimeError("The mic dropped out")

    with closing(capture(CaptureBuffer(audio["channel"]), audio["device"],
                         LIMIT_MS // 1000 + 2, on_gap=gap)) as frames:
        yield from frames


def read_wav(path):
    with wave.open(str(path), "rb") as clip:
        if (clip.getframerate(), clip.getnchannels(), clip.getsampwidth()) != (RATE, 1, 2):
            raise ValueError(f"{path.name} must be 16 kHz, 16-bit mono")
        return clip.readframes(clip.getnframes())


def save(pcm):
    RECORDINGS.mkdir(exist_ok=True)
    path = RECORDINGS / f"{datetime.now():%Y%m%d-%H%M%S}.wav"
    with wave.open(str(path), "wb") as clip:
        clip.setnchannels(1)
        clip.setsampwidth(2)
        clip.setframerate(RATE)
        clip.writeframes(pcm)
    print(f"  Saved {path.name}")


def turn(result, frames, live=False, google=None):
    """Run one turn and return its audio."""
    heard = bytearray()
    for frame in frames:
        heard.extend(frame)
        if google:
            google.feed(frame)
        for name in result.feed(frame):
            if live:
                print(f"  {result.elapsed / 1000:4.1f}s  {name.upper()} {'stopped listening' if name == 'old' else 'starts its reply'}", flush=True)
        if result.done:
            break
    return bytes(heard)


def live(make, listen, keep, key=None, worker=None, phrases=()):
    results = []  # (delays, transcripts)
    print("Say one complete request per turn, pauses included. Then stay quiet until the result.")
    if phrases:
        print("Read each phrase aloud. At … stop for about a second, as if thinking.")
    try:
        while not phrases or len(results) < len(phrases):
            phrase = phrases[len(results)] if phrases else None
            if phrase:
                print(f"\n{len(results) + 1}/{len(phrases)}   {phrase}")
            choice = input(f"{'' if phrase else chr(10)}Enter to speak, r to redo the last one, q to quit › ").strip().lower()
            if choice == "q":
                break
            if choice == "r":
                results = results[:-1]
                continue
            if choice:
                continue
            result = make()
            google = Google(key) if key else None
            try:
                frames = listen()
                try:
                    print("  Listening", flush=True)
                    pcm = turn(result, frames, live=True, google=google)
                finally:
                    frames.close()
                print("  Mic off")
                if result.last_speech is None:
                    print("  No speech heard. Try again.")
                    continue
                delays = report(result)
                results.append((delays, transcripts(result, pcm, google, worker, phrase)))
            except (OSError, RuntimeError) as error:
                print(f"  {error}. This turn doesn't count. Try again.")
                continue
            finally:
                if google:
                    google.close()
            if keep:
                save(pcm)
    except (EOFError, KeyboardInterrupt):
        print()
    finally:
        summary([d for d, _ in results], [t for _, t in results])


def paced(pcm):
    """Google live expects audio at the speed it was spoken."""
    began = monotonic()
    for i in range(0, len(pcm) - FRAME + 1, FRAME):
        sleep(max(0, began + (i + FRAME) / RATE / 2 - monotonic()))
        yield pcm[i:i + FRAME]


def replay(make, folder, key=None, worker=None):
    paths = sorted(folder.glob("*.wav"))
    if not paths:
        raise ValueError(f"No .wav files in {folder}")
    results = []
    for path in paths:
        result = make()
        pcm = read_wav(path) + bytes(RATE * 2 * (result.quiet_ms + 100) // 1000)
        google = Google(key) if key else None
        try:
            frames = paced(pcm) if key else (pcm[i:i + FRAME] for i in range(0, len(pcm) - FRAME + 1, FRAME))
            pcm = turn(result, frames, google=google)
            print(f"\n{path.name}")
            delays = report(result)
            results.append((delays, {} if result.last_speech is None else transcripts(result, pcm, google, worker, None)))
        finally:
            if google:
                google.close()
    summary([d for d, _ in results], [t for _, t in results])


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    mode = parser.add_mutually_exclusive_group(required=True)
    mode.add_argument("--mic", action="store_true", help="speak and compare, one turn per Enter")
    mode.add_argument("--pi", action="store_true", help="the same with the Pi's ReSpeaker")
    mode.add_argument("--replay", type=Path, nargs="?", const=RECORDINGS, metavar="FOLDER",
                      help="run saved clips again (default: recordings)")
    parser.add_argument("--guided", action="store_true", help="read a fixed list aloud and score the text")
    parser.add_argument("--google", action="store_true",
                        help="send each turn to Google's free tier, which may use and review it")
    parser.add_argument("--whisper", action="store_true", help="also run local Whisper (Pi, staged with run.sh --turn)")
    parser.add_argument("--save", action="store_true", help="keep each spoken turn in recordings")
    parser.add_argument("--device", type=int, help="input number from python -m sounddevice")
    parser.add_argument("--silence-ms", type=int, help="old detector's pause")
    parser.add_argument("--min-dbfs", type=int, help="old detector's level floor")
    parser.add_argument("--pause-ms", type=int, default=200, help="new: quiet before asking Smart Turn")
    parser.add_argument("--hold-ms", type=int, default=400, help="new: quiet before preparing a reply")
    parser.add_argument("--fallback-ms", type=int, default=1500, help="new: quiet that always counts as finished")
    parser.add_argument("--threshold", type=float, default=0.5, help="new: score that counts as finished")
    parser.add_argument("--unsure-ms", type=int, default=1500, help="new: quiet needed when Smart Turn is unsure")
    parser.add_argument("--think-ms", type=int, default=800, help="pretend time to prepare a reply")
    args = parser.parse_args()
    if not 0 < args.threshold <= 1 or not 30 <= args.pause_ms <= args.hold_ms <= args.fallback_ms <= 5000 or not 0 <= args.think_ms <= 5000:
        parser.error("Need 0 < threshold <= 1 and 30 <= pause-ms <= hold-ms <= fallback-ms <= 5000, 0 <= think-ms <= 5000")
    if args.guided and args.replay:
        parser.error("--guided needs --mic or --pi")
    try:
        config = endpoint_settings(default_config(), args.silence_ms, args.min_dbfs, alsa=args.pi)
        smart_turn = SmartTurn()
        smart_turn([0.0] * RATE)  # The first run is slower. Don't charge it to a turn.
        print(f"Old: {config['speech']['silence_timeout_ms']} ms of quiet  |  New: check at "
              f"{args.pause_ms} ms, prepare at {args.hold_ms} ms if {args.threshold:.0%} finished, always at {args.fallback_ms} ms, reply takes {args.think_ms} ms")

        def make():
            return Comparison(config, smart_turn, args.think_ms, pause_ms=args.pause_ms, hold_ms=args.hold_ms, unsure_ms=args.unsure_ms,
                              fallback_ms=args.fallback_ms, threshold=args.threshold)

        key = google_key() if args.google else None
        if key:
            print("Google hears everything from Enter until 'Mic off'. Tell anyone nearby.")
        if args.whisper:
            from benchmark.tune import resident
        with resident() if args.whisper else nullcontext() as worker:
            if args.replay:
                replay(make, args.replay, key, worker)
            else:
                live(make, (lambda: respeaker(config["audio"])) if args.pi else (lambda: microphone(args.device)),
                     args.save, key, worker, PHRASES if args.guided else ())
    except (OSError, RuntimeError, ValueError) as error:
        parser.error(str(error))


if __name__ == "__main__":
    main()
