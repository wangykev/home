"""Voice conversations. One mic, local detection and optional local transcription."""

import argparse
from contextlib import closing, nullcontext
from math import inf
import os
from pathlib import Path
import signal
import sys
from threading import Thread
from uuid import uuid4

import yaml

from core_link import BATCH, connected
from main import CaptureBuffer, FRAMES_PER_SECOND, WINDOW, WINDOW_MS, capture
from meter import SpeechDetector, swatch
import pause
from playback import DEFAULT_SPEAKER
from ring import session_ring
from voice_config import default_config, settings, validate_conversation, validate_speech
from wake import Button, Detector, load_model


class Conversation:
    """Advance on captured audio time. Only a matching reply can open follow-up."""

    def __init__(self, config, detector, on_audio, notify, link=None, *, judge=None, guess=None, live=None):
        self.config = config
        self.detector = detector
        self.on_audio = on_audio
        self.notify = notify
        self.judge = judge  # Hears whether a pause ends the request. None leaves it to the timer.
        self.guess = guess  # Gets the request so far at a pause, and None if it goes on.
        self.live = live  # Lets Core hear the request as it is spoken. None leaves it to Whisper.
        self.living = False  # It is hearing this one.
        self.draft = None  # What its words say about the pause, once they are ready.
        self.score = None  # How finished this pause sounds, from 0 to 1.
        self.worded = False  # The words have had their say.
        self.verdict = None
        self.pressed = False
        self.guessed = False
        self.paused = 0  # Quiet before the last request ended, in ms.
        self.link = link
        self.channel = link.channel if link else None
        self.sent = 0
        self.acknowledged = False
        self.buffer = CaptureBuffer(config["audio"]["channel"])
        self.pcm = bytearray()
        timing = config["conversation"]
        self.pre_roll = timing["pre_roll_ms"] // WINDOW_MS
        self.wait = timing["no_speech_timeout_ms"] // WINDOW_MS
        self.limit = timing["max_speech_seconds"] * FRAMES_PER_SECOND
        self.follow = timing["follow_up_seconds"] * FRAMES_PER_SECOND
        self.state = "IDLE"
        self.turn = self.speech = self.reason = None
        self.elapsed = self.frames = self.completed = self.follow_ups = 0

    def _enter(self, state, reason):
        self.state = state
        self.elapsed = 0
        self.notify(state, reason)

    def cancel(self, reason):
        if self.channel and self.turn and not self.acknowledged:
            self.channel.send(self.turn, "cancel", reason=reason)
        if self.living:
            self.living = False
            self.live.stop()
        self._resumed()
        self.pcm.clear()
        self.buffer.reset()
        self.turn = self.speech = None
        self._enter("IDLE", reason)

    def _resumed(self):
        """Forget what the last pause sounded like."""
        self.verdict = self.draft = self.score = None
        self.worded = False
        if self.guessed:
            self.guessed = False
            self.guess(None)

    def _pause(self):
        """Settle how long this pause may last. The timer stands until there's a verdict."""
        activity = self.speech.activity
        self.paused = activity.quiet_ms + WINDOW_MS
        if self.judge is None:
            return
        if activity.quiet_ms == pause.ASK_MS:
            self.verdict = self.judge.ask(self.pcm)
        if self.verdict and self.verdict.done():
            verdict, self.verdict = self.verdict, None
            if verdict.exception():
                return
            self.score = verdict.result()
            activity.timeout = pause.patience(self.score)
        if self.score is None or self.worded:
            return
        if self.guess is None:
            activity.timeout = pause.patience(self.score, (0, 0))
            return
        if self.draft is None:  # Or Whisper is still busy with an earlier pause.
            self.draft = self.guess(bytes(self.pcm))
            self.guessed = self.draft is not None
        elif self.draft.done():
            self.worded = True
            activity.timeout = pause.patience(self.score, self.draft.result())

    def _listening(self, frame):
        """Core decides when the request is over. Returns whether it still listens."""
        self.live.feed(frame)
        quiet = self.speech.activity.quiet_ms
        reply = self.live.step(self.pcm, quiet)
        if reply is None:
            return True
        self.living = False
        if reply is False:
            print("       CORE       couldn't listen, so Whisper does", flush=True)
            self.speech.activity.timeout = self.speech.timeout  # The timer ends it, maybe at once.
            return False
        if not reply["text"]:
            self.cancel("nothing was said")
            return True
        ago = reply.get("ago")
        self.paused = ago if type(ago) is int and 0 <= ago <= 20000 else quiet
        self.pcm.clear()
        self.buffer.reset()
        self.speech = None
        self.completed += 1
        self._enter("THINKING", "speech ended")
        self.live.said(self.turn, reply["text"])
        return True

    def gap(self):
        self.cancel("capture gap")
        self.detector.gap()

    def reply_started(self, turn):
        if self.state == "THINKING" and self.turn == turn:
            self._enter("SPEAKING", "reply started")

    def playback_done(self, turn):
        if self.state != "SPEAKING" or self.turn != turn:
            return
        self.finish_turn()

    def finish_turn(self):
        self.turn = None
        self.buffer.reset()  # No playback or processing audio in the next turn.
        if self.follow:
            self.speech = SpeechDetector(self.config)
            self._enter("FOLLOW_UP", f"listening for {self.follow // FRAMES_PER_SECOND}s")
        else:
            self._enter("IDLE", "follow-up disabled")

    def carry(self):
        """Think about what they added. Core has the words already."""
        self._resumed()
        self.pcm.clear()
        self.buffer.reset()
        self.speech = None
        self.turn, self.reason = uuid4().hex, "follow_up"
        self._enter("THINKING", "carried on")
        return self.turn

    def _wake(self, reason):
        self.reason = reason
        self.turn = uuid4().hex
        self.sent = 0
        self.acknowledged = False
        if self.channel:
            self.channel.send(self.turn, "wake", reason=reason)

    def _check_link(self):
        # A connection change invalidates the keyword history and the entire turn.
        current = self.link.channel
        if current and current.failed:
            current = None
        if current is not self.channel:
            self.cancel("Core reconnected" if current else "Core unavailable")
            self.channel = current
            self.detector.reset()
            return False
        if not current:
            self.buffer.reset()
            return False
        reply = current.result(self.turn)
        if reply:
            if (self.state != "THINKING" or reply["type"] != "done"
                    or reply.get("audio_bytes") != self.sent):
                self.cancel("Core cancelled or byte count mismatch")
                return False
            self.acknowledged = True
            print(f"       CORE       {self.sent} bytes acknowledged", flush=True)
        if self.state == "THINKING" and not self.acknowledged and self.elapsed >= 3 * FRAMES_PER_SECOND:
            self.cancel("Core reply timeout")
            return False
        return True

    def press(self):
        """Do what the wake word does, from a button. Nothing happens during a request."""
        self.pressed = self.state == "IDLE"

    def feed(self, frame: bytes, *, draining=False):
        """Consume the newest frame from self.buffer, including it exactly once."""
        self.frames += 1
        self.elapsed += 1
        if draining:
            # Advance cooldown but keep recognition-time audio out of later turns.
            self.detector.feed(frame, armed=False)
            self.buffer.reset()
            return
        if self.link and not self._check_link():
            return
        woke = self.detector.feed(frame, armed=self.state == "IDLE") or self.pressed
        self.pressed = False
        if self.state == "IDLE":
            if woke:
                self.detector.reset()  # Discard keyword history before rearming.
                self._wake("wake_word")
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
                self._wake("follow_up")
                self.follow_ups += 1
            if self.channel:
                self.channel.start(self.turn, "follow_up" if follow else "wake_word")
            # Include the voting window plus pre-roll without duplicating this frame.
            onset = min(self.elapsed, self.speech.activity.votes.maxlen)
            size = min(onset + self.pre_roll, self.limit) * WINDOW.size
            self.pcm.extend(self.buffer.snapshot()[-size:])
            self._enter("CAPTURING", "follow-up" if follow else "wake word")
            if self.live:
                self.living = self.live.begin(self.turn, self.pcm)
                if self.living:
                    self.speech.activity.timeout = inf
        else:
            self.pcm.extend(frame)
            if self.living and self._listening(frame):
                # Core ends a request at 20 s by itself. Then this is only for when it didn't.
                if self.living and len(self.pcm) >= (self.limit + 3 * FRAMES_PER_SECOND) * WINDOW.size:
                    self.cancel("capture limit")
                return
            if activity == "PAUSE":
                self._pause()
            elif activity == "SPEECH":
                self._resumed()
                self.speech.activity.timeout = self.speech.timeout

        if self.sent + len(self.pcm) >= self.limit * WINDOW.size:
            self.cancel("capture limit")
            return
        if self.channel:
            # Stream complete 50 ms batches immediately. Only the tail may be short.
            while self.pcm and (len(self.pcm) >= BATCH or activity == "END"):
                chunk = bytes(self.pcm[:BATCH])
                self.channel.send(self.turn, chunk)
                self.sent += len(chunk)
                del self.pcm[:BATCH]
        if activity == "END":
            if self.channel:
                self.channel.send(self.turn, "audio_end")
            else:
                self.guessed = False  # It was right.
                self.on_audio(self.turn, bytes(self.pcm))
            self.verdict = self.draft = self.score = None
            self.worded = False
            self.pcm.clear()
            self.buffer.reset()
            self.speech = None
            self.completed += 1
            self._enter("THINKING", "speech ended")


def keyboard(session, diary):
    """Enter starts a request. Words before it are a note for the test report."""
    def wait():
        while line := os.read(0, 1024):  # sys.stdin could crash Python when it ends meanwhile.
            text = line.decode(errors="replace").strip()
            if text and diary:
                diary.note("person", text=text)
                print("       NOTED", flush=True)
            elif not text:
                session.press()

    Thread(target=wait, name="venus-enter", daemon=True).start()


def run(config, detector, seconds, show=None, link=None, whisper=None, judge=None, diary=None):
    def notify(state, reason):
        if diary:
            diary.note("state", state=state, why=reason)
        if show is not None:
            show(state.lower())
        color = config["ring"]["colors"][state.lower()]
        print(f"{session.frames / FRAMES_PER_SECOND:5.2f}s {swatch(color)}{state:10} {reason}",
              flush=True)

    def discard(turn, pcm):
        print(f"       END        {len(pcm) // WINDOW.size * WINDOW_MS} ms discarded", flush=True)

    session = Conversation(config, detector, whisper.submit if whisper else discard, notify, link,
                           judge=judge, guess=whisper.guess if whisper else None, live=whisper.live if whisper else None)
    mode = "active speech to Core" if link else "RAM only"
    output = "local Whisper · terminal text only" if whisper else "silent mock reply"
    if whisper and (whisper.chat or whisper.link):
        mode, output = "audio to Core after the wake word" if whisper.live else "local audio", "completed transcripts to Core · " + (
            "spoken replies" if whisper.play else "terminal replies")
    length = "until stopped" if seconds == inf else f"for {seconds}s"
    print(f"Starting mic {length} | {mode} | {output} | Ctrl+C to stop")
    def gap():
        if diary:
            diary.note("microphone_interrupted")
        session.gap()

    by_hand = isinstance(detector, Button)
    notify("IDLE", "press Enter, or Hey Venus on the page" if by_hand else "say Hey Venus")
    if by_hand or diary:
        keyboard(session, diary)
    try:
        with closing(capture(session.buffer, config["audio"]["device"], seconds,
                             on_gap=gap)) as frames:
            for frame in frames:
                if whisper:
                    whisper.feed(session, frame)
                    continue
                session.feed(frame)
                # Stand in for Core and playback without blocking capture.
                if (session.state == "THINKING" and session.elapsed >= 500 // WINDOW_MS
                        and (not link or session.acknowledged)):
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


def interrupt(*_):
    raise KeyboardInterrupt


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    action = parser.add_mutually_exclusive_group(required=True)
    action.add_argument("--seconds", type=int, help="open mic for 1–60 seconds")
    action.add_argument("--always", action="store_true",
                        help="listen until stopped, through Core restarts. Needs --venus")
    action.add_argument("--check-config", action="store_true", help="validate without the mic")
    parser.add_argument("--ring", action="store_true", help="drive the ReSpeaker LEDs during capture")
    parser.add_argument("--save", type=Path, metavar="FOLDER",
                        help="save the sound, words and timing of each request there. Needs --venus")
    parser.add_argument("--button", action="store_true",
                        help="Enter or the page starts a request instead of the wake word. Needs --venus")
    output = parser.add_mutually_exclusive_group()
    output.add_argument("--whisper", action="store_true", help="transcribe after wake on the Pi")
    output.add_argument("--gemini", action="store_true", help="local Whisper and replies via foreground Core")
    output.add_argument("--venus", action="store_true",
                        help="local Whisper, and answers from the running Core, which can act on them")
    output.add_argument("--core", action="store_true", help="send active turns to development Core")
    parser.add_argument("--speaker", default=DEFAULT_SPEAKER,
                        help="ALSA output for --gemini or --venus, or none for text only")
    parser.add_argument("--config", type=Path, default=default_config())
    parser.add_argument("--silence-ms", type=int, help="temporary end pause in 10 ms steps")
    parser.add_argument("--min-dbfs", type=int, help="temporary speech level floor")
    parser.add_argument("--follow-up-seconds", type=int, help="temporary window, zero disables")
    parser.add_argument("--max-speech-seconds", type=int, help="temporary capture cap")
    args = parser.parse_args()
    if (args.ring or args.core or args.whisper or args.gemini or args.venus) and args.check_config:
        parser.error("--ring, --core, --gemini, --venus and --whisper require the mic")
    if args.always and not args.venus:
        parser.error("--always requires --venus")
    if (args.button or args.save) and not args.venus:
        parser.error("--button and --save require --venus")
    if args.seconds is not None and not 1 <= args.seconds <= 60:
        parser.error("--seconds must be 1–60")
    if args.always:
        args.seconds = inf
        signal.signal(signal.SIGTERM, interrupt)  # A service stop also restores the ring.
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
        speech = config["speech"]
        if args.silence_ms is not None:
            speech["silence_timeout_ms"] = args.silence_ms
        if args.min_dbfs is not None:
            speech["min_speech_dbfs"] = args.min_dbfs
        validate_speech(speech)
        with nullcontext() if args.button else closing(load_model(args.config.parent / wake["model"], wake["sha256"])) as model:
            detector = Button() if args.button else Detector(model, wake["threshold"], wake["cooldown_ms"])
            print(f"{'No wake word' if args.button else f'Hey Venus {detector.threshold}'} | {config['audio']['channel']} "
                  f"| wait {timing['no_speech_timeout_ms']} ms "
                  f"| pause {speech['silence_timeout_ms']} ms | cap {timing['max_speech_seconds']}s | follow-up {timing['follow_up_seconds']}s")
            if args.check_config:
                SpeechDetector(config).classify(bytes(WINDOW.size))
                detector.check_silence()
                print("Silence OK | mic disabled")
                return 0
            lights = session_ring(config["ring"]) if args.ring else nullcontext()
            connection = connected() if args.core else nullcontext()
            recognition = nullcontext()
            if args.whisper or args.gemini or args.venus:
                from benchmark.handsfree import local_whisper
                recognition = local_whisper(
                    chat=args.gemini or args.venus,
                    speaker=None if args.speaker == "none" else args.speaker,
                    # Core may wait 20 s for its turn, then search or write a recipe for 45 s.
                    patience=70 if args.venus else 18, always=args.always, ring=args.venus)
            # Your own --silence-ms is a fixed pause. Development Core streams instead.
            ear = None if args.core or args.silence_ms is not None else pause.judge()
            with (closing(ear) if ear else nullcontext(), recognition as whisper,
                  connection as link, lights as show):
                if args.silence_ms is None and whisper and (whisper.chat or whisper.link):
                    whisper.listen(ear)
                if not args.save:
                    return run(config, detector, args.seconds, show, link=link, whisper=whisper, judge=ear)
                from diary import Diary, Screen
                with closing(Diary(args.save)) as diary:
                    screen = sys.stdout = Screen(sys.stdout, args.save / "screen.txt")
                    try:
                        diary.note("settings", settings=config)
                        whisper.save(diary)
                        return run(config, detector, args.seconds, show, link=link, whisper=whisper, judge=ear, diary=diary)
                    finally:
                        screen.flush()
                        sys.stdout = screen.real
    except KeyboardInterrupt:
        return 130
    except (OSError, RuntimeError, ValueError, yaml.YAMLError) as error:
        parser.error(str(error))


if __name__ == "__main__":
    sys.exit(main())
