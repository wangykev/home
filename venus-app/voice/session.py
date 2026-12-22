"""Foreground conversation test. One mic, local detection and a silent mock reply."""

import argparse
from contextlib import closing, nullcontext
from pathlib import Path
import sys
from uuid import uuid4

import yaml

from main import CaptureBuffer, FRAMES_PER_SECOND, WINDOW, WINDOW_MS, capture
from meter import SpeechDetector, swatch
from ring import session_ring
from voice_config import default_config, settings, validate_conversation
from wake import Detector, load_model


class Conversation:
    """Advance on captured audio time. Only a matching reply can open follow-up."""

    def __init__(self, config, detector, on_audio, notify):
        self.config = config
        self.detector = detector
        self.on_audio = on_audio
        self.notify = notify
        self.buffer = CaptureBuffer(config["audio"]["channel"])
        self.pcm = bytearray()
        timing = config["conversation"]
        self.pre_roll = timing["pre_roll_ms"] // WINDOW_MS
        self.wait = timing["no_speech_timeout_ms"] // WINDOW_MS
        self.limit = timing["max_speech_seconds"] * FRAMES_PER_SECOND
        self.follow = timing["follow_up_seconds"] * FRAMES_PER_SECOND
        self.state = "IDLE"
        self.turn = self.speech = None
        self.elapsed = self.frames = self.completed = self.follow_ups = 0

    def _enter(self, state, reason):
        self.state = state
        self.elapsed = 0
        self.notify(state, reason)

    def cancel(self, reason):
        self.pcm.clear()
        self.buffer.reset()
        self.turn = self.speech = None
        self._enter("IDLE", reason)

    def gap(self):
        self.cancel("capture gap")
        self.detector.gap()

    def reply_started(self, turn):
        if self.state == "THINKING" and self.turn == turn:
            self._enter("SPEAKING", "reply started")

    def playback_done(self, turn):
        if self.state != "SPEAKING" or self.turn != turn:
            return
        self.turn = None
        self.buffer.reset()  # Never use playback audio as follow-up pre-roll.
        if self.follow:
            self.speech = SpeechDetector(self.config)
            self._enter("FOLLOW_UP", f"listening for {self.follow // FRAMES_PER_SECOND}s")
        else:
            self._enter("IDLE", "follow-up disabled")

    def feed(self, frame: bytes):
        """Consume the newest frame from self.buffer, including it exactly once."""
        self.frames += 1
        self.elapsed += 1
        woke = self.detector.feed(frame, armed=self.state == "IDLE")
        if self.state == "IDLE":
            if woke:
                self.detector.reset()  # Discard keyword history before rearming.
                self.turn = uuid4().hex
                self.speech = SpeechDetector(self.config)
                self._enter("LISTENING", "Hey Venus")
            return
        if self.state in ("THINKING", "SPEAKING"):
            return

        # Only post-wake frames vote for command onset. The history is audio only.
        activity, *_ = self.speech.classify(frame)
        if self.state in ("LISTENING", "FOLLOW_UP"):
            follow = self.state == "FOLLOW_UP"
            if activity != "SPEECH":
                if self.elapsed >= (self.follow if follow else self.wait):
                    self.cancel("follow-up expired" if follow else "no speech")
                return
            if follow:
                self.turn = uuid4().hex
                self.follow_ups += 1
            # Include the voting window plus pre-roll without duplicating this frame.
            onset = min(self.elapsed, self.speech.activity.votes.maxlen)
            size = min(onset + self.pre_roll, self.limit) * WINDOW.size
            self.pcm.extend(self.buffer.snapshot()[-size:])
            self._enter("CAPTURING", "follow-up" if follow else "wake word")
        else:
            self.pcm.extend(frame)

        if len(self.pcm) >= self.limit * WINDOW.size:
            self.cancel("capture limit")
        elif activity == "END":
            # Only complete turns reach the consumer. No audio survives in the session.
            self.on_audio(self.turn, bytes(self.pcm))
            self.pcm.clear()
            self.buffer.reset()
            self.speech = None
            self.completed += 1
            self._enter("THINKING", "speech ended")


def run(config, detector, seconds, show=None):
    def notify(state, reason):
        if show is not None:
            show(state.lower())
        color = config["ring"]["colors"][state.lower()]
        print(f"{session.frames / FRAMES_PER_SECOND:5.2f}s {swatch(color)}{state:10} {reason}",
              flush=True)

    def discard(turn, pcm):
        print(f"       END        {len(pcm) // WINDOW.size * WINDOW_MS} ms discarded", flush=True)

    session = Conversation(config, detector, discard, notify)
    print(f"Starting mic for {seconds}s | RAM only | silent mock reply | Ctrl+C to stop")
    notify("IDLE", "say Hey Venus")
    try:
        with closing(capture(session.buffer, config["audio"]["device"], seconds,
                             on_gap=session.gap)) as frames:
            for frame in frames:
                session.feed(frame)
                # Stand in for Core and playback without blocking capture.
                if session.state == "THINKING" and session.elapsed == 500 // WINDOW_MS:
                    session.reply_started(session.turn)
                elif session.state == "SPEAKING" and session.elapsed == FRAMES_PER_SECOND:
                    session.playback_done(session.turn)
    except KeyboardInterrupt:
        return 130
    finally:
        session.cancel("stopped")
        print(f"Mic off | frames={session.frames} wakes={detector.wakes} "
              f"turns={session.completed} follow_ups={session.follow_ups} gaps={detector.gaps}")
    return 0


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    action = parser.add_mutually_exclusive_group(required=True)
    action.add_argument("--seconds", type=int, help="open mic for 1–60 seconds")
    action.add_argument("--check-config", action="store_true", help="validate without the mic")
    parser.add_argument("--ring", action="store_true", help="drive the ReSpeaker LEDs during capture")
    parser.add_argument("--config", type=Path, default=default_config())
    parser.add_argument("--follow-up-seconds", type=int, help="temporary window, zero disables")
    parser.add_argument("--max-speech-seconds", type=int, help="temporary capture cap")
    args = parser.parse_args()
    if args.ring and args.check_config:
        parser.error("--ring requires --seconds")
    if args.seconds is not None and not 1 <= args.seconds <= 60:
        parser.error("--seconds must be 1–60")
    try:
        config = settings(args.config)
        if "wake" not in config or "conversation" not in config:
            raise ValueError("copy wake and conversation from voice.example.yaml")
        wake = config["wake"]
        timing = config["conversation"]
        for key in ("follow_up_seconds", "max_speech_seconds"):
            if getattr(args, key) is not None:
                timing[key] = getattr(args, key)
        validate_conversation(timing)
        with closing(load_model(args.config.parent / wake["model"], wake["sha256"])) as model:
            detector = Detector(model, wake["threshold"], wake["cooldown_ms"])
            print(f"Hey Venus {detector.threshold} | {config['audio']['channel']} | SHA-256 OK "
                  f"| wait {timing['no_speech_timeout_ms']} ms "
                  f"| cap {timing['max_speech_seconds']}s | follow-up {timing['follow_up_seconds']}s")
            if args.check_config:
                SpeechDetector(config).classify(bytes(WINDOW.size))
                detector.check_silence()
                print("Silence OK | mic disabled")
                return 0
            lights = session_ring(config["ring"]) if args.ring else nullcontext()
            with lights as show:
                return run(config, detector, args.seconds, show)
    except KeyboardInterrupt:
        return 130
    except (OSError, RuntimeError, ValueError, yaml.YAMLError) as error:
        parser.error(str(error))


if __name__ == "__main__":
    sys.exit(main())
