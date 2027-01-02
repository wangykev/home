"""Keep capture running while one completed turn goes to the local Whisper process."""

from concurrent.futures import Future, ThreadPoolExecutor
from contextlib import contextmanager, nullcontext
import sys
from time import monotonic, time
from uuid import uuid4

from live import live
from playback import Heard

from .tune import recognize, resident

STALE = 60  # Seconds. A reminder isn't said later than this.
CHIME_EVERY = 4  # Seconds. The quiet between chimes lets "Hey Venus, stop" through.


class Draft:
    """What Core makes of the words so far. It knows the rules for both the page and Voice."""

    def __init__(self, decode, chat):
        self.decode = decode
        self.chat = chat
        self.turn = uuid4().hex
        self.asked = None
        self.answer = None

    def done(self):
        if self.answer is not None:
            return True
        if not self.decode.done():
            return False
        if self.asked is None:
            text = "" if self.decode.exception() else self.decode.result()[0]
            if not self.chat or not text or not text.isprintable() or len(text.encode()) > 2048:
                self.answer = 0, 0
                return True
            self.asked = monotonic()
            self.chat.send(self.turn, "words", text=text)
            return False
        self.answer = self.chat.judged(self.turn)
        if self.answer is None and monotonic() - self.asked > 0.3:
            self.answer = 0, 0  # Never keep anyone waiting for this.
        return self.answer is not None

    def result(self):
        return self.answer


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
        self.early = None  # A decode that began before the request was sure to be over.
        self.turn = None
        self.stopped = 0  # When the last request ended, after its closing pause.
        self.transcripts = 0
        self.times = {}  # Milliseconds since the last request ended. Core saves them.
        self.heard = Heard()
        self.live = None  # Sends each request's sound to Core, if it wants it.
        self.addition = None  # What they added, until it can be asked.
        self.held = bytearray()  # Waits for them to finish talking.
        self.received = 0
        self.silent = 0  # When Venus last made a sound.
        self.notice = None  # The reminder being said.
        self.diary = None  # Saves everything for a test report.

    def listen(self, judge):
        self.live = live(lambda: self.chat, judge, self.said)

    def mark(self, name, at=None):
        self.times[name] = round(1000 * ((monotonic() if at is None else at) - self.stopped), 1)

    def start(self, pcm):
        began = monotonic()
        decode = self.decode(pcm)
        decode.began, decode.ended = began, None
        decode.add_done_callback(lambda done: setattr(done, "ended", monotonic()))
        return decode

    def guess(self, pcm):
        """Read the request so far, if Whisper is free, and return what its words say.

        None means it went on after all.
        """
        if pcm is None:
            if self.early and self.early.done():
                self.early = None
            elif self.early:
                self.early.dropped = True  # Whisper can't stop halfway.
        elif self.early is None or self.early.done():
            self.early = self.start(pcm)
            return Draft(self.early, self.chat)
        return None

    def submit(self, turn, pcm):
        if self.pending is not None:
            raise RuntimeError("Previous transcription still running")
        self.turn = turn
        self.stopped = monotonic()
        self.times = {"began": round(1000 * time(), 1)}
        self.heard = Heard()
        self.deadline = self.stopped + 45
        early, self.early = self.early, None
        self.pending = self.start(pcm) if early is None or getattr(early, "dropped", False) else early
        if self.chat:
            self.chat.send(turn, "heard")  # Core gets its voice ready meanwhile.

    def said(self, turn, text):
        """Core heard the request itself. Whisper isn't needed."""
        self.turn = turn
        self.stopped = monotonic()
        self.times = {"began": round(1000 * time(), 1), "live": 1}
        self.heard = Heard()
        self.pending = Future()
        self.pending.set_result((text, 0, 0, 0))
        self.pending.began = self.pending.ended = self.stopped

    def audible(self):
        now = monotonic()
        return bool(self.chiming or self.notice) or now < self.silent + .25 or bool(self.sound) and bool(
            self.heard.waiting or now < self.heard.until + .35)

    def listen_on(self, session, frame):
        """They can add to a request for a moment after it. Core says what becomes of that."""
        if session.state not in ("THINKING", "SPEAKING", "IDLE"):
            self.live.stop()
            return
        more = self.live.more(frame, self.audible())
        if more and isinstance(more.get("text"), str) and more["text"]:
            self.addition = more
            if more.get("what") == "join" and more.get("first"):  # The answer to both replaces this one.
                self.hush()
                self.carry_on(session)

    def carry_on(self, session):
        more, self.addition = self.addition, None
        joined = more.get("what") == "join" and isinstance(more.get("first"), str)
        self.pending = None
        self.turn = session.carry()
        self.stopped = monotonic()
        self.times = {"began": round(1000 * time(), 1), "live": 1}
        self.heard = Heard()
        print("       MORE     " + f"  ·  {more['text']}" * self.words, flush=True)
        self.ask(session, more["text"], **({"first": more["first"]} if joined else {"also": True}))

    def ask(self, session, text, **more):
        self.active = True
        self.awaiting = session.turn
        self.received = 0
        self.held.clear()
        self.deadline = monotonic() + self.patience
        self.chat.send(self.turn, "ask", reason=session.reason, text=text, **more)
        print("       CORE       waiting for reply…", flush=True)

    def remind(self, session):
        """Say a reminder while nobody is talking. Its chime comes first."""
        n = self.notice
        if n is None:
            if (not self.chat or not self.chat.notices or session.state != "IDLE" or self.chiming or self.sound or self.addition
                    or self.bell and self.chat.ringing and monotonic() >= self.next_chime):
                return
            n = self.chat.notices.popleft()
            if self.play is None or monotonic() - n["at"] > STALE:
                return
            n["chat"] = self.chat
            try:
                n["sound"] = self.play()
            except OSError as error:
                print(f"       REMINDER   could not open the speaker ({type(error).__name__})", flush=True)
                return
            self.notice = n
            print("       REMINDER " + f"  ·  {n['text']}" * self.words, flush=True)
        if session.state != "IDLE" or n["sound"].done():
            n["sound"].stop()
            self.notice = None
            self.silent = monotonic()
            return
        pcm, done = n["chat"].reminder(n)
        if pcm:
            n["sound"].feed(pcm)
        if done and not n.get("finished"):
            n["finished"] = True
            n["sound"].finish()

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

    def save(self, diary):
        self.diary = diary
        for source in (self.link, self.chat, self.link and self.link.channel):
            if source:
                source.tap = diary.message
        if self.live:
            self.live.tap = diary.note
        self.play = self.play and diary.player(self.play)
        self.bell = self.bell and diary.player(self.bell)

    def feed(self, session, frame):
        if self.diary:
            self.diary.frame(frame, session.state, getattr(session.detector, "score", None))
        self.step(session, frame)
        self.ring(session)
        self.remind(session)

    def ring(self, session):
        """Chime while a timer rings, but never over a turn. The mic stays armed."""
        ringing = bool(self.bell and self.chat and self.chat.ringing and session.state == "IDLE" and not self.notice)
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
            if self.chat.wake:
                self.chat.wake = False
                session.press()
            if self.live and self.live.adding:
                self.listen_on(session, frame)
            if self.addition and session.state in ("IDLE", "FOLLOW_UP"):
                self.hush()
                self.carry_on(session)
            elif session.state in ("LISTENING", "CAPTURING"):
                self.addition = None  # They have asked something new.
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
        decode, self.pending = self.pending, None
        text, delay, _, _ = decode.result()
        if session.turn != self.turn or session.state != "THINKING":
            return
        if not text or not text.isprintable() or len(text.encode()) > 2048:
            session.cancel("no text recognized")
            return
        self.transcripts += 1
        who = "HEARD LIVE" if "live" in self.times else f"WHISPER    {delay:.0f} ms"
        print(f"       {who}" + f"  ·  {text}" * self.words, flush=True)
        if self.chat is None:
            session.finish_turn()
            return
        self.times["pause"] = session.paused
        self.times["whisper"] = round(delay, 1)
        self.times["head_start"] = round(max(0, 1000 * (self.stopped - decode.began)), 1)
        self.mark("text")
        self.mark("ready", max(self.stopped, decode.ended or monotonic()))
        self.ask(session, text)

    def receive(self, session, frame):
        session.feed(frame, draining=True)
        reply = self.chat.result(self.awaiting)
        line = self.chat.line
        if line and line.get("session_id") == self.awaiting and self.play:
            if "shown" not in line:
                line["shown"] = True
                print(f"       VENUS      {line.get('answer') if self.words else 'looks it up'}", flush=True)
            problem = self.output(self.chat.audio(self.awaiting)[0])
            if problem:
                print(f"       VOICE      {problem}", flush=True)
        if not reply:
            if monotonic() < self.deadline:
                return
            if not self.link:
                raise TimeoutError("Core conversation timed out")
            self.awaiting = None
            session.cancel("Core took too long")
            return
        self.awaiting = None
        self.mark("answer")
        answer = reply.get("answer")
        if reply["type"] != "done" or not isinstance(answer, str) or not answer.isprintable() or not answer:
            session.cancel(reply.get("reason", "Core cancelled"))
            return
        print(f"       VENUS      {answer if self.words else 'answered'}", flush=True)
        spoken = reply.get("speech") is True
        if self.play is None or not spoken and self.sound is None:
            session.finish_turn()
            return
        self.speaking = True
        self.ended = not spoken
        if not spoken:  # Only the line before it was.
            self.heard.finish(monotonic())
            self.sound.finish()
        self.asked = monotonic()
        session.reply_started(session.turn)

    def hush(self):
        if self.sound:
            self.sound.stop()
            self.silent = monotonic()
        self.sound = None
        self.held.clear()
        self.speaking = False

    def first_word(self):
        if self.heard.word is None:
            return
        self.mark("playing", self.heard.started)
        self.mark("word", self.heard.word)
        total = self.times.get("pause", 0) + self.times["word"]
        print(f"       VOICE      first word {total:.0f} ms after you stopped talking", flush=True)

    def output(self, pcm):
        """Pass sound to the speaker. Returns what went wrong, if anything."""
        self.received += len(pcm)
        self.held += pcm
        if not self.held or self.sound is None and self.live and self.live.talking():
            return None  # Not over their words.
        pcm = bytes(self.held)
        self.held.clear()
        problem = None
        if self.sound is None:
            try:
                self.sound = self.play()
            except OSError as error:
                problem = f"could not open the speaker ({type(error).__name__})"
            self.mark("sound")
        if self.sound:
            self.sound.feed(pcm)
        silent = self.heard.word is None
        self.heard.feed(pcm, monotonic())
        if silent:
            self.first_word()
        return problem

    def speak(self, session, frame):
        """Pass audio on as it arrives. The answer is already on screen if this fails."""
        session.feed(frame, draining=True)  # Venus must not hear herself.
        pcm, end = self.chat.audio(session.turn)
        problem = self.output(pcm)
        if end and not self.ended and not self.held:
            self.ended = True
            if end.get("reason"):
                print(f"       VOICE      stopped: {end['reason']}", flush=True)
            silent = self.heard.word is None
            self.heard.finish(monotonic())
            if silent:
                self.first_word()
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
        if self.heard.started is not None:
            self.times["gap"] = round(1000 * max(self.heard.gaps, default=0), 1)
            self.times["gaps"] = len(self.heard.gaps)
        self.chat.send(session.turn, "played", times=self.times)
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
            if whisper.live:
                whisper.live.close()
            whisper.quiet()
            whisper.hush()
            if whisper.notice:
                whisper.notice["sound"].stop()
