"""Keep capture running while one completed turn goes to the local Whisper process."""

from concurrent.futures import ThreadPoolExecutor
from contextlib import contextmanager, nullcontext
from time import monotonic

from .tune import recognize, resident


class HandsFree:
    def __init__(self, submit, chat=None, play=None, patience=18):
        self.chat = chat
        self.patience = patience  # Seconds to wait for an answer.
        self.play = play  # Opens the speaker for one reply.
        self.sound = None
        self.speaking = False
        self.awaiting = None
        self.active = False
        self.decode = submit
        self.pending = None
        self.turn = None
        self.transcripts = 0

    def submit(self, turn, pcm):
        if self.pending is not None:
            raise RuntimeError("Previous transcription still running")
        self.turn = turn
        self.deadline = monotonic() + 45
        self.pending = self.decode(pcm)

    def feed(self, session, frame):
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
        if monotonic() >= self.deadline:
            raise TimeoutError("Local Whisper timed out")
        if not self.pending.done():
            return
        text, delay, _, _ = self.pending.result()
        self.pending = None
        if session.turn != self.turn or session.state != "THINKING":
            return
        if not text or not text.isprintable() or len(text.encode()) > 2048:
            session.cancel("no text recognized")
            return
        self.transcripts += 1
        print(f"       WHISPER    {delay:.0f} ms  ·  {text}", flush=True)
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
        if monotonic() >= self.deadline:
            raise TimeoutError("Core conversation timed out")
        reply = self.chat.result(self.awaiting)
        if not reply:
            return
        self.awaiting = None
        answer = reply.get("answer")
        if reply["type"] != "done" or not isinstance(answer, str) or not answer.isprintable() or not answer:
            session.cancel(reply.get("reason", "Core cancelled"))
            return
        print(f"       VENUS      {answer}", flush=True)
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
                print(f"       VOICE      first audio after {1000 * (monotonic() - self.asked):.0f} ms", flush=True)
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
def local_whisper(*, chat=False, speaker=None, patience=18):
    from core_link import connected
    from playback import Playback

    connection = connected("gemini", spoken=speaker is not None) if chat else nullcontext()
    # Exit in reverse order so Ctrl+C stops the child before joining the pipe reader.
    with ThreadPoolExecutor(max_workers=1) as pool, resident() as worker, connection as link:
        def submit(pcm):
            return pool.submit(recognize, worker, pcm, "medium", 4, alarm=False)

        play = (lambda: Playback(speaker)) if link and link.spoken else None
        whisper = HandsFree(submit, link.channel if link else None, play, patience)
        try:
            yield whisper
        finally:
            whisper.hush()
