"""Detect one complete utterance from 10 ms mono frames on either microphone."""

from collections import deque
import math
import sys

from main import WINDOW, WINDOW_MS
from meter import SpeechDetector


class NoSpeech(RuntimeError):
    """A quiet turn can be retried without restarting the recognizer."""


class TurnLimit(RuntimeError):
    """Do not transcribe an utterance cut off by the capture limit."""


def capture_seconds(config):
    timing = config["conversation"]
    return math.ceil(timing["no_speech_timeout_ms"] / 1000) + timing["max_speech_seconds"]


def speech_frames(frames, config, *, display=True):
    """Keep pre-roll and onset. Discard an incomplete turn by raising."""
    detector = SpeechDetector(config)
    timing = config["conversation"]
    history = deque(maxlen=detector.activity.votes.maxlen + timing["pre_roll_ms"] // WINDOW_MS)
    limit = timing["max_speech_seconds"] * 1000
    captured = 0
    for index, frame in enumerate(frames):
        state, energy, *_ = detector.classify(frame)
        elapsed = (index + 1) * WINDOW_MS
        if display and index % 5 == 0 and sys.stdout.isatty():
            level = 10 * math.log10(max(1, energy / (WINDOW.size // 2)) / 32768**2)
            label = "Speak now" if state == "SILENCE" else state.title()
            pause = f"  {detector.activity.quiet_ms}/{detector.timeout} ms" if state == "PAUSE" else ""
            print(f"\r\033[K● {label:<10} {elapsed / 1000:4.1f}s  {level:5.1f} dBFS{pause}",
                  end="", flush=True)
        if not captured:
            history.append(frame)
            if state != "SPEECH":
                if elapsed >= timing["no_speech_timeout_ms"]:
                    raise NoSpeech("No speech detected. Ready to try again.")
                continue
            captured = len(history) * WINDOW_MS
        else:
            captured += WINDOW_MS
        if captured > limit or (captured == limit and state != "END"):
            raise TurnLimit("Speech limit reached. Incomplete turn discarded.")
        if history:
            yield from history
            history.clear()
        else:
            yield frame
        if state == "END":
            return
    raise RuntimeError("Mic ended before the speech endpoint. Turn discarded.")
