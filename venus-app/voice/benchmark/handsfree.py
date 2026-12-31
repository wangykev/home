"""Keep capture running while one completed turn goes to the local Whisper process."""

from concurrent.futures import ThreadPoolExecutor
from contextlib import contextmanager, nullcontext
import sys
from time import monotonic

from .tune import recognize, resident

CHIME_EVERY = 4  # Seconds. The quiet between chimes lets "Hey Venus, stop" through.


class HandsFree:
    def __init__(self, submit, chat=None, play=None, patience=18, link=None, words=True, bell=None):
        self.chat = chat
        self.link = link  # Set to follow Core through restarts instead of stopping.
        self.offline = False
        self.bell = bell  # Opens the speaker and plays one chime.
        self.chiming = None
        self.next_chime = 0
        self.words = words  # Print what was said. Never into a system log.
        self.patience = patience  # Seconds to wait for an answer.
        self.play = play  # Opens the speaker for one reply.
        self.sound = None
        self.speaking = False
        self.awaiting = None
        self.active = False
        self.decode = submit
        self.pending = None
        self.turn = None
        self.stopped = 0  # When the last request ended, after its closing pause.
        self.transcripts = 0

    def submit(self, turn, pcm):
        if self.pending is not None:
            raise RuntimeError("Previous transcription still running")
        self.turn = turn
        self.stopped = monotonic()
        self.deadline = self.stopped + 45
        self.pending = self.decode(pcm)
        if self.chat:
            self.chat.send(turn, "heard")  # Core gets its voice ready meanwhile.

    def online(self, session):
        """Follow the current connection. A change drops the turn, never replays it."""
        current = self.link.channel
        if current and current.failed:
            current = None
        if current is not self.chat or (current is None and not self.offline):
            self.hush()
            if session.state != "IDLE":
                session.cancel("Core disconnected")
            session.detector.reset()
            self.chat = current
            self.active = False
            self.awaiting = None
            self.offline = current is None
            if self.offline:
                session.notify("ERROR", "no connection to Core, not listening")
            else:
                session.notify("IDLE", "connected to Core, say Hey Venus")
        return current is not None

    def feed(self, session, frame):
        self.step(session, frame)
        self.ring(session)

    def ring(self, session):
        """Chime while a timer rings, but never over a turn. The mic stays armed."""
        ringing = bool(self.bell and self.chat and self.chat.ringing and session.state == "IDLE")
        if self.chiming and (not ringing or self.chiming.done()):
            if self.chiming.done() and self.chiming.failed:
                print("       TIMER      speaker failed. Try voice/playback.py --chime", flush=True)
            self.quiet()
        if ringing and not self.chiming and monotonic() >= self.next_chime:
            self.next_chime = monotonic() + CHIME_EVERY
            try:
                self.chiming = self.bell()
            except OSError as error:
                print(f"       TIMER      could not open the speaker ({type(error).__name__})", flush=True)

    def quiet(self):
        if self.chiming:
            self.chiming.stop()
        self.chiming = None

    def step(self, session, frame):
        if self.link and not self.online(session):
            session.feed(frame, draining=True)
            return
        if self.chat:
            if self.chat.failed:
                raise RuntimeError("Conversation link lost. Restart the foreground trial.")
            if self.active and session.state == "IDLE":
                self.hush()
                self.chat.send(None, "reset")  # Also stops Core sending speech.
                self.active = False
                self.awaiting = None
            if self.awaiting:
                self.receive(session, frame)
                return
            if self.speaking:
                self.speak(session, frame)
                return
        if self.pending is None:
            session.feed(frame)
            return

        # Keep draining ALSA while thinking. After a capture gap, wait for the
        # cancelled result to drain before arming the next wake. Never queue PCM.
        session.feed(frame, draining=True)
        if not self.pending.done():
            if monotonic() >= self.deadline:
                raise TimeoutError("Local Whisper timed out")
            return
        text, delay, _, _ = self.pending.result()
        self.pending = None
        if session.turn != self.turn or session.state != "THINKING":
            return
        if not text or not text.isprintable() or len(text.encode()) > 2048:
            session.cancel("no text recognized")
            return
        self.transcripts += 1
        print(f"       WHISPER    {delay:.0f} ms" + f"  ·  {text}" * self.words, flush=True)
        if self.chat is None:
            session.finish_turn()
            return
        self.active = True
        self.awaiting = session.turn
        self.deadline = monotonic() + self.patience
        self.chat.send(self.turn, "ask", reason=session.reason, text=text)
        print("       CORE       waiting for reply…", flush=True)

    def receive(self, session, frame):
        session.feed(frame, draining=True)
        reply = self.chat.result(self.awaiting)
        if not reply:
            if monotonic() < self.deadline:
                return
            if not self.link:
                raise TimeoutError("Core conversation timed out")
            self.awaiting = None
            session.cancel("Core took too long")
            return
        self.awaiting = None
        answer = reply.get("answer")
        if reply["type"] != "done" or not isinstance(answer, str) or not answer.isprintable() or not answer:
            session.cancel(reply.get("reason", "Core cancelled"))
            return
        print(f"       VENUS      {answer if self.words else 'answered'}", flush=True)
        if self.play is None or reply.get("speech") is not True:
            session.finish_turn()
            return
        self.speaking = True
        self.ended = False
        self.received = 0
        self.asked = monotonic()
        session.reply_started(session.turn)

    def hush(self):
        if self.sound:
            self.sound.stop()
        self.sound = None
        self.speaking = False

    def speak(self, session, frame):
        """Pass audio on as it arrives. The answer is already on screen if this fails."""
        session.feed(frame, draining=True)  # Venus must not hear herself.
        pcm, end = self.chat.audio(session.turn)
        problem = None
        if pcm:
            if self.sound is None:
                try:
                    self.sound = self.play()
                except OSError as error:
                    problem = f"could not open the speaker ({type(error).__name__})"
                pause = session.config["speech"]["silence_timeout_ms"]
                total = pause + 1000 * (monotonic() - self.stopped)
                print(f"       VOICE      first audio after {1000 * (monotonic() - self.asked):.0f} ms"
                      f"  ·  {total:.0f} ms since you stopped talking", flush=True)
            if self.sound:
                self.sound.feed(pcm)
            self.received += len(pcm)
        if end and not self.ended:
            self.ended = True
            if end.get("reason"):
                print(f"       VOICE      stopped: {end['reason']}", flush=True)
            if self.sound:
                self.sound.finish()
        if self.sound and self.sound.done() and self.sound.failed:
            problem = "speaker failed. Try voice/playback.py --test"
        # Allow for the length of the audio plus 15 s for a stalled provider or speaker.
        elif monotonic() - self.asked > 15 + self.received / 32000:
            problem = "timed out"
        if problem:
            print(f"       VOICE      {problem}", flush=True)
        elif not self.ended or (self.sound and not self.sound.done()):
            return
        self.hush()
        self.chat.send(session.turn, "played")
        session.playback_done(session.turn)


@contextmanager
def local_whisper(*, chat=False, speaker=None, patience=18, always=False, ring=False):
    from core_link import connected
    from playback import Playback, chime

    ring = ring and speaker is not None
    if ring:
        chime()  # Work it out before the mic opens.

    def bell():
        sound = Playback(speaker)
        sound.feed(chime())
        sound.finish()
        return sound

    connection = connected("gemini", spoken=speaker is not None, keep=always, ring=ring) if chat else nullcontext()
    # Exit in reverse order so Ctrl+C stops the child before joining the pipe reader.
    with ThreadPoolExecutor(max_workers=1) as pool, resident() as worker, connection as link:
        def submit(pcm):
            return pool.submit(recognize, worker, pcm, "medium", 4, alarm=False)

        play = (lambda: Playback(speaker)) if link and (link.spoken or always and speaker) else None
        whisper = HandsFree(submit, link.channel if link else None, play, patience,
                            link=link if always else None, words=not always or sys.stdout.isatty(),
                            bell=bell if ring else None)
        try:
            yield whisper
        finally:
            whisper.quiet()
            whisper.hush()
