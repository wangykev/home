"""Keep capture running while one completed turn goes to the local Whisper process."""

from concurrent.futures import ThreadPoolExecutor
from contextlib import contextmanager, nullcontext
from time import monotonic

from .tune import recognize, resident


class HandsFree:
    def __init__(self, submit, chat=None):
        self.chat = chat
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
                self.chat.send(None, "reset")
                self.active = False
                self.awaiting = None
            if self.awaiting:
                self.receive(session, frame)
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
        self.deadline = monotonic() + 18
        self.chat.send(self.turn, "ask", reason=session.reason, text=text)
        print("       GEMINI     waiting for reply…", flush=True)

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
        session.finish_turn()


@contextmanager
def local_whisper(*, chat=False):
    from core_link import connected

    connection = connected("gemini") if chat else nullcontext()
    # Exit in reverse order so Ctrl+C stops the child before joining the pipe reader.
    with ThreadPoolExecutor(max_workers=1) as pool, resident() as worker, connection as link:
        def submit(pcm):
            return pool.submit(recognize, worker, pcm, "medium", 4, alarm=False)

        yield HandsFree(submit, link.channel if link else None)
