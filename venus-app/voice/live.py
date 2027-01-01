"""Send the sound of a request to Core while it is spoken, and get its words back.

Core passes it to Gemini's live transcription and decides when the request is over, with
the virtual home's rules. Silero runs here, in its own process, so that Core can tell a
voice from noise. Anything that goes wrong leaves the request to Whisper.
"""

from queue import Empty, Queue
import select
import subprocess
from threading import Thread

import pause

FRAME = 1024      # Bytes. 32 ms, as Core and Silero want it.
UNKNOWN = 255     # In place of how likely a voice is, from 0 to 100.
SILENT_MS = 6000  # Quiet after which Core should have answered.


class Silero:
    """How likely each frame is a voice. UNKNOWN once it has failed."""

    def __init__(self, command):
        self.child = subprocess.Popen(command, stdin=subprocess.PIPE, stdout=subprocess.PIPE, bufsize=0,
                                      start_new_session=True)  # Ctrl+C is for Voice, which then closes this.
        self.ready = False
        self.failed = False

    def line(self, wait):
        text = b""
        while not text.endswith(b"\n"):
            if not select.select([self.child.stdout], [], [], wait)[0]:
                return None if not text else self.fail()
            more = self.child.stdout.read(64)
            if not more:
                return self.fail()
            text += more
        return text

    def fail(self):
        if not self.failed:
            print("Silero stopped. Loudness alone finds your voice.", flush=True)
        self.failed = True

    def chance(self, turn, frame):
        if not self.failed and not self.ready:
            self.ready = self.line(0) is not None
        if self.failed or not self.ready:
            return UNKNOWN
        try:
            self.child.stdin.write(turn.to_bytes(4, "little") + frame)
        except OSError:
            pass  # The missing answer says so.
        answer = self.line(0.5)
        if answer is None:
            self.fail()
            return UNKNOWN
        return round(100 * float(answer))

    def close(self):
        self.failed = True
        self.child.kill()
        self.child.wait()


class Live:
    """One request at a time. Nothing here makes the caller wait."""

    def __init__(self, chat, judge, said, ear=None):
        self.chat = chat  # Returns the current connection to Core, or None.
        self.judge = judge  # Smart Turn, or None.
        self.said = said  # Gets the turn and Core's message once a request is over.
        self.ear = ear
        self.turn = self.channel = self.verdict = None
        self.count = 0
        self.held = bytearray()
        self.queue = Queue()
        self.worker = Thread(target=self._send, name="venus-live", daemon=True)
        self.worker.start()

    def _send(self):
        while (item := self.queue.get()) is not None:
            channel, turn, count, frame = item
            chance = self.ear.chance(count, frame) if self.ear else UNKNOWN
            if turn == self.turn:  # Not after it ended.
                channel.send(turn, frame + bytes([chance]))

    def begin(self, turn, pcm):
        """Whether Core listens along. pcm is the start of the request."""
        channel = self.chat()
        if channel is None or channel.failed or not channel.listens:
            return False
        self.turn, self.channel, self.verdict = turn, channel, None
        self.count += 1
        self.held.clear()
        channel.listened = channel.judge = None
        channel.send(turn, "listen")
        self.feed(pcm)
        return True

    def feed(self, pcm):
        self.held += pcm
        while len(self.held) >= FRAME:
            self.queue.put((self.channel, self.turn, self.count, bytes(self.held[:FRAME])))
            del self.held[:FRAME]

    def step(self, pcm, quiet_ms):
        """Core's message about the request once it is over, or False if Whisper should take it."""
        c = self.channel
        if c.judge == self.turn:
            c.judge = None
            self.verdict = self.judge.ask(pcm) if self.judge else None
            if self.verdict is None:
                c.send(self.turn, "sound", score=-1)
        if self.verdict and self.verdict.done():
            verdict, self.verdict = self.verdict, None
            c.send(self.turn, "sound", score=-1 if verdict.exception() else verdict.result())
        reply = c.listened
        if reply and reply.get("session_id") == self.turn:
            c.listened = self.turn = None
            if isinstance(reply.get("text"), str) and not reply.get("reason"):
                return reply
            return False
        if c.failed or quiet_ms >= SILENT_MS:
            self.stop()
            return False
        return None

    def stop(self):
        if self.turn is None:
            return
        turn, self.turn = self.turn, None
        while True:
            try:
                self.queue.get_nowait()
            except Empty:
                break
        self.channel.send(turn, "listen_end")

    def close(self):
        self.stop()
        self.queue.put(None)
        self.worker.join(2)
        if self.ear:
            self.ear.close()


def live(chat, judge, said):
    command = pause.command("hear.py", "silero_vad.onnx")
    if command is None:
        print("Silero isn't installed, so loudness alone finds your voice. Run voice/get-turn.sh.", flush=True)
    return Live(chat, judge, said, Silero(command) if command else None)
