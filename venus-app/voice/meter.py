"""Foreground speech meter. No recording, networking, wake inference or LED writes."""

import argparse
from collections import deque
from contextlib import closing
import math
import os
from pathlib import Path
import sys

import webrtcvad
import yaml

from main import CaptureBuffer, SAMPLE_RATE, WINDOW, WINDOW_MS, capture
from voice_config import default_config, settings

REFRESH_FRAMES = 100 // WINDOW_MS


class Activity:
    """Smooth WebRTC decisions using audio time, independent of ALSA read timing."""

    def __init__(self, silence_ms: int, start_ms: int):
        self.timeout = silence_ms
        self.required = start_ms // WINDOW_MS
        self.votes = deque(maxlen=self.required + 50 // WINDOW_MS)
        self.active = False
        self.quiet_ms = 0

    def step(self, speech: bool) -> str:
        if not self.active:
            self.votes.append(speech)
            if sum(self.votes) < self.required:
                return "SILENCE"
            self.active = True
            self.votes.clear()
        if speech:
            self.quiet_ms = 0
            return "SPEECH"
        self.quiet_ms += WINDOW_MS
        if self.quiet_ms < self.timeout:
            return "PAUSE"
        self.active = False
        self.quiet_ms = 0
        return "END"


def swatch(color: str) -> str:
    if not sys.stdout.isatty() or "NO_COLOR" in os.environ or os.getenv("TERM") == "dumb":
        return ""
    r, g, b = bytes.fromhex(color[1:])
    return f"\033[48;2;{r};{g};{b}m  \033[0m "


class SpeechDetector:
    """Use identical WebRTC, level and timing decisions in both diagnostics."""

    def __init__(self, config: dict):
        self.mode = config["speech"]["vad_aggressiveness"]
        self.timeout = config["speech"]["silence_timeout_ms"]
        self.start_ms = config["speech"]["start_ms"]
        self.minimum = config["speech"]["min_speech_dbfs"]
        self.min_energy = (32768 * 10 ** (self.minimum / 20)) ** 2 * (WINDOW.size // 2)
        self.reset()

    def reset(self):
        self.vad = webrtcvad.Vad(self.mode)
        self.activity = Activity(self.timeout, self.start_ms)

    def classify(self, frame: bytes) -> tuple[str, int, bool, bool]:
        if len(frame) != WINDOW.size:
            raise ValueError("expected one 10 ms mono frame")
        voiced = self.vad.is_speech(frame, SAMPLE_RATE)
        was_active = self.activity.active
        energy = sum(s * s for s in WINDOW.unpack(frame))
        # A bump can leave WebRTC positive for several quiet frames. Require
        # energy in the same frame, easing by ~6 dB during ongoing speech.
        threshold = self.min_energy / 4 if was_active else self.min_energy
        qualified = voiced and energy >= threshold
        return self.activity.step(qualified), energy, voiced, qualified


class Meter(SpeechDetector):
    def __init__(self, config: dict):
        super().__init__(config)
        self.colors = config["ring"]["colors"]
        self.frames = self.starts = self.ends = self.gaps = 0
        self.last_line = 0
        self.energy = self.votes = self.accepted = self.count = 0

    def gap(self):
        self.gaps += 1
        self.reset()
        self.energy = self.votes = self.accepted = self.count = 0

    def feed(self, frame: bytes):
        was_active = self.activity.active
        state, energy, voiced, qualified = self.classify(frame)
        self.frames += 1
        self.starts += int(not was_active and self.activity.active)
        self.ends += int(state == "END")
        self.energy += energy
        self.votes += int(voiced)
        self.accepted += int(qualified)
        self.count += 1
        if self.count < REFRESH_FRAMES and state != "END":
            return

        # Show raw WebRTC votes alongside frames that passed the level check.
        rms = math.sqrt(self.energy / (self.count * (WINDOW.size // 2)))
        db = 20 * math.log10(max(rms, 1) / 32768)
        width = max(0, min(20, round((db + 80) / 4)))
        ring = {"SPEECH": "capturing", "PAUSE": "listening"}.get(state, "idle")
        pause = self.timeout if state == "END" else self.activity.quiet_ms
        line = (f"{swatch(self.colors[ring])}{state:7} [{'#' * width:<20}] {db:5.1f} dBFS "
                f"VAD {self.votes:2} pass {self.accepted:2}/{self.count:<2}  {pause:4} ms")
        if sys.stdout.isatty():
            print("\r" + line, end="\n" if state == "END" else "", flush=True)
        elif state == "END" or self.frames - self.last_line >= 100:
            print(line, flush=True)
            self.last_line = self.frames
        self.energy = self.votes = self.accepted = self.count = 0


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    action = parser.add_mutually_exclusive_group(required=True)
    action.add_argument("--seconds", type=int, metavar="N", help="open mic for 1–60 seconds")
    action.add_argument("--check-config", action="store_true", help="preview without audio")
    parser.add_argument("--config", type=Path, help="path to a complete Voice YAML file")
    parser.add_argument("--mode", type=int, choices=range(4), help="temporary VAD override")
    parser.add_argument("--min-dbfs", type=int, metavar="DB", help="temporary speech level floor")
    parser.add_argument("--start-ms", type=int, metavar="MS", help="speech required to start")
    args = parser.parse_args()
    if args.seconds is not None and not 1 <= args.seconds <= 60:
        parser.error("--seconds must be 1–60")
    path = args.config or default_config()
    try:
        config = settings(path)
    except (OSError, ValueError, yaml.YAMLError) as error:
        parser.error(f"{path}: {error}")
    if args.mode is not None:
        config["speech"]["vad_aggressiveness"] = args.mode
    if args.min_dbfs is not None:
        if not -90 <= args.min_dbfs <= 0:
            parser.error("--min-dbfs must be between -90 and 0")
        config["speech"]["min_speech_dbfs"] = args.min_dbfs
    if args.start_ms is not None:
        if not 10 <= args.start_ms <= 500 or args.start_ms % WINDOW_MS:
            parser.error("--start-ms must be 10–500 in 10 ms steps")
        config["speech"]["start_ms"] = args.start_ms
    audio = config["audio"]
    meter = Meter(config)
    print(f"{path.name} | {audio['device']} | {audio['channel']} | "
          f"VAD {meter.mode} | {meter.minimum} dBFS | start {meter.start_ms} ms | "
          f"end {meter.timeout} ms")
    if args.check_config:
        for name, color in meter.colors.items():
            print(f"{swatch(color)}{name:10} {color}")
        return 0

    buffer = CaptureBuffer(audio["channel"])
    print(f"Starting mic for {args.seconds} s | RAM only | Ctrl+C to stop", flush=True)
    try:
        with closing(capture(buffer, audio["device"], args.seconds, on_gap=meter.gap)) as frames:
            for frame in frames:
                meter.feed(frame)
    except KeyboardInterrupt:
        return 130
    except (OSError, RuntimeError) as error:
        print(f"Capture failed: {error}", file=sys.stderr)
        return 1
    finally:
        buffer.reset()
        print(f"\nMic off | frames={meter.frames} starts={meter.starts} "
              f"ends={meter.ends} gaps={meter.gaps}")
    return 0


if __name__ == "__main__":
    sys.exit(main())
