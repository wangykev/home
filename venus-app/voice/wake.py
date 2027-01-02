"""Foreground Hey Venus confidence meter. No recordings, network or LED writes."""

import argparse
from collections import deque
from contextlib import closing
import hashlib
import json
import math
from pathlib import Path
import sys

from pymicro_wakeword import MicroWakeWord, MicroWakeWordFeatures
import yaml

from main import CaptureBuffer, FRAMES_PER_SECOND, WINDOW, WINDOW_MS, capture
from voice_config import default_config, settings, validate_wake


def load_model(path: Path, digest: str) -> MicroWakeWord:
    """Check the exported pair before handing the binary to native code."""
    spec = json.loads(path.read_text(encoding="utf-8"))
    if not isinstance(spec, dict) or spec.get("wake_word") != "Hey Venus" or (
        spec.get("type"), spec.get("version"), spec.get("model")
    ) != ("micro", 2, "hey_venus.tflite"):
        raise ValueError("expected a Hey Venus v2 microWakeWord manifest")
    micro = spec.get("micro")
    if (not isinstance(micro, dict) or micro.get("feature_step_size") != WINDOW_MS
            or micro.get("sliding_window_size") != 5
            or type(micro.get("probability_cutoff")) not in (int, float)
            or not 0 < micro["probability_cutoff"] < 1):
        raise ValueError("expected the M4.2a 10 ms model with five-score smoothing")
    binary = path.with_name("hey_venus.tflite")
    if hashlib.sha256(binary.read_bytes()).hexdigest() != digest:
        raise ValueError(f"SHA-256 mismatch for {binary}. Check the candidate and YAML.")
    return MicroWakeWord.from_config(path)


class Button:
    """In place of the wake word, until there is a model. Conversation.press starts each request."""

    wakes = gaps = 0

    def gap(self):
        self.gaps += 1

    def reset(self):
        pass

    def feed(self, frame, *, armed=True):
        return False


class Detector:
    """Advance one 10 ms frame at a time. WebRTC speech gating is independent."""

    def __init__(self, model, threshold: float, cooldown_ms: int):
        self.model = model
        self.threshold = threshold
        self.cooldown = cooldown_ms // WINDOW_MS
        self.frames = self.wakes = self.gaps = self.ready_at = 0
        self.peak = 0.
        self._clear()

    def _clear(self):
        self.frontend = MicroWakeWordFeatures()
        self.features = 0
        self.above = False
        self.score = 0.

    def gap(self):
        # A restart invalidates both frontend history and model state.
        self.gaps += 1
        self.reset()

    def reset(self):
        self.model.reset()
        self._clear()

    def check_silence(self):
        """Exercise a fresh detector without starting capture."""
        for _ in range(FRAMES_PER_SECOND):
            self.feed(bytes(WINDOW.size))
        if self.wakes or self.features < self.model.stride * self.model.sliding_window_size:
            raise RuntimeError("model failed the silence check")

    def feed(self, frame: bytes, *, armed: bool = True) -> bool:
        if len(frame) != WINDOW.size:
            raise ValueError("expected one 10 ms mono frame")
        self.frames += 1
        if not armed:
            return False  # Cooldown still elapses while handling a turn.
        for features in self.frontend.process_streaming(frame):
            score = self.model.process_streaming_prob(features)
            self.features += 1
            # The binding returns placeholder zeros between stride boundaries.
            # They must not rearm a sustained high score or flicker the meter.
            if self.features % self.model.stride:
                continue
            if score is None or not 0 <= score <= 1:
                raise RuntimeError("invalid model score")
            self.score = score
            self.peak = max(self.peak, score)
            crossed = not self.above and score > self.threshold
            self.above = score > self.threshold
            if crossed and self.frames >= self.ready_at:
                self.wakes += 1
                self.ready_at = self.frames + self.cooldown
                return True
        return False


def monitor(detector: Detector, audio: dict, seconds: int) -> int:
    buffer = CaptureBuffer(audio["channel"])
    tty = sys.stdout.isatty()
    refresh = FRAMES_PER_SECOND // 10 if tty else FRAMES_PER_SECOND
    recent = deque(maxlen=FRAMES_PER_SECOND)

    def gap():
        recent.clear()
        detector.gap()

    print(f"Starting mic for {seconds} s | RAM only | Ctrl+C to stop", flush=True)
    try:
        with closing(capture(buffer, audio["device"], seconds, on_gap=gap)) as frames:
            for frame in frames:
                woke = detector.feed(frame)
                recent.append(detector.score)
                if not woke and detector.frames % refresh:
                    continue
                state = "COOLDOWN" if detector.frames < detector.ready_at else "IDLE"
                width = round(14 * detector.score)
                line = (f"{detector.frames / FRAMES_PER_SECOND:5.2f}s "
                        f"{'WAKE' if woke else state:8} [{'#' * width:<14}] "
                        f"{detector.score:.4f}/{detector.threshold:.4f} 1s={max(recent):.4f} "
                        f"wakes={detector.wakes} gaps={detector.gaps}")
                print(("\r" if tty else "") + line, end="\n" if woke or not tty else "", flush=True)
    except KeyboardInterrupt:
        return 130
    finally:
        buffer.reset()
        print(f"\nMic off | frames={detector.frames} wakes={detector.wakes} "
              f"peak={detector.peak:.4f} gaps={detector.gaps}")
    return 0


class StereoPair:
    """Split the same ALSA reads for two independent detectors."""

    def __init__(self):
        self.left = CaptureBuffer("left")
        self.right = CaptureBuffer("right")

    def feed(self, chunk):
        return zip(self.left.feed(chunk), self.right.feed(chunk), strict=True)

    def reset(self):
        self.left.reset()
        self.right.reset()


class Trial:
    """Keep only numeric measurements for one channel during a prompt."""

    def __init__(self, detector):
        self.detector = detector
        self.peak = 0.0
        self.energy = self.samples = self.clips = self.wakes = 0

    def feed(self, frame):
        self.wakes += int(self.detector.feed(frame))
        self.peak = max(self.peak, self.detector.score)
        samples = WINDOW.unpack(frame)
        self.energy += sum(s * s for s in samples)
        self.samples += len(samples)
        self.clips += samples.count(-32768) + samples.count(32767)

    def summary(self):
        rms = math.sqrt(self.energy / self.samples)
        db = 20 * math.log10(rms / 32768) if rms else -math.inf
        return f"score={self.peak:.4f} rms={db:.1f}dBFS clips={self.clips} wakes={self.wakes}"


def compare(left, right, device):
    prompts = ["Room noise only"] + ["Hey Venus", "Hey Venus, turn the lights on"] * 3
    buffer = StereoPair()

    def gap():
        left.gap()
        right.gap()

    print("Starting mic for 35 s | RAM only | Ctrl+C to stop", flush=True)
    try:
        with closing(capture(buffer, device, 35, on_gap=gap)) as frames:
            for i, prompt in enumerate(prompts, 1):
                print(f"{i}/7  {prompt}", flush=True)
                a, b = Trial(left), Trial(right)
                for _ in range(5 * FRAMES_PER_SECOND):
                    lframe, rframe = next(frames)
                    a.feed(lframe)
                    b.feed(rframe)
                print(f"  L {a.summary()}\n  R {b.summary()}", flush=True)
    except KeyboardInterrupt:
        return 130
    finally:
        buffer.reset()
        print(f"Mic off | frames={left.frames} left={left.wakes} right={right.wakes} gaps={left.gaps}")
    return 0


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    action = parser.add_mutually_exclusive_group(required=True)
    action.add_argument("--seconds", type=int, help="open the mic for 1–60 seconds")
    action.add_argument("--check-config", action="store_true", help="check model on silence, mic off")
    action.add_argument("--compare", action="store_true", help="open mic for a 35 s stereo comparison")
    parser.add_argument("--config", type=Path, default=default_config())
    parser.add_argument("--threshold", type=float, help="temporary score threshold")
    args = parser.parse_args()
    if args.seconds is not None and not 1 <= args.seconds <= 60:
        parser.error("--seconds must be 1–60")
    try:
        config = settings(args.config)
        if "wake" not in config:
            raise ValueError("copy the wake section from voice.example.yaml into your config")
        wake = config["wake"]
        if args.threshold is not None:
            wake["threshold"] = args.threshold
            validate_wake(wake)
        path = args.config.parent / wake["model"]
        audio = config["audio"]
        with closing(load_model(path, wake["sha256"])) as model:
            detector = Detector(model, wake["threshold"], wake["cooldown_ms"])
            channel = "left + right" if args.compare else audio["channel"]
            print(f"Hey Venus | {audio['device']} | {channel} | "
                  f"threshold {detector.threshold} | cooldown {wake['cooldown_ms']} ms | "
                  f"SHA-256 OK {wake['sha256'][:12]}")
            if args.check_config:
                detector.check_silence()
                print(f"Silence OK | peak={detector.peak:.4f} | mic disabled")
                return 0
            if args.compare:
                with closing(load_model(path, wake["sha256"])) as other:
                    right = Detector(other, wake["threshold"], wake["cooldown_ms"])
                    return compare(detector, right, audio["device"])
            return monitor(detector, audio, args.seconds)
    except (OSError, ValueError, RuntimeError, yaml.YAMLError) as error:
        parser.error(str(error))


if __name__ == "__main__":
    sys.exit(main())
