"""Send the sound of a request to Core while it is spoken, and get its words back.

Core passes it to Gemini's live transcription and decides when the request is over, with
the virtual home's rules. Silero runs here, in its own process, so that Core can tell a
voice from noise. Anything that goes wrong leaves the request to Whisper.
"""

from collections import deque
from math import sqrt
from queue import Empty, Queue
import select
import subprocess
from threading import Thread
from time import monotonic

import pause

FRAME = 1024      # Bytes. 32 ms, as Core and Silero want it.
UNKNOWN = 255     # In place of how likely a voice is, from 0 to 100.
SILENT_MS = 6000  # Quiet after which Core should have answered.

# After a request, Core hears a few more seconds, in case they add something. It is over
# soon, however long the answer takes, because later talk is more often a conversation.
MORE = 3.0        # Seconds after their last word.
UNFINISHED = 6.0  # The same when it sounded far from finished.
JUDGING = 5.0     # For Core to decide about what it heard.
LONGEST = 8.0     # For what they add.
# While Venus talks, only what is about as loud as the request was gets through, along with
# the moment before. The ReSpeaker takes out most of her voice, but not all of it.
NEAR = .3
TRAILING = .18    # Once they are talking, the softer end of the sentence counts too.
FAINTEST = .008
AHEAD = 12        # Frames.
ONSET = .5        # An answer waits this long for a sound that Core doesn't take for them.
STOPPED = .6      # And this long after their last sound.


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


def loudness(frame):
    samples = memoryview(frame).cast("h")
    return sqrt(sum(s * s for s in samples) / len(samples)) / 32768


class Live:
    """One request at a time. Nothing here makes the caller wait."""

    def __init__(self, chat, judge, said, ear=None):
        self.chat = chat  # Returns the current connection to Core, or None.
        self.judge = judge  # Smart Turn, or None.
        self.said = said  # Gets the turn and Core's message once a request is over.
        self.ear = ear
        self.turn = self.channel = self.verdict = None
        self.count = 0
        self.adding = False  # The request is over, and this is for what they add.
        self.peak = 0.0
        self.tap = None  # Hears when the gate opens and shuts, for a test report.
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
        channel.listened = channel.judge = channel.more = channel.going = None
        self.adding, self.peak = False, 0.0
        channel.send(turn, "listen")
        self.feed(pcm)
        return True

    def feed(self, pcm):
        self.held += pcm
        for frame in self._frames():
            self.peak = max(self.peak, loudness(frame))
            self._put(frame)

    def _frames(self):
        while len(self.held) >= FRAME:
            frame = bytes(self.held[:FRAME])
            del self.held[:FRAME]
            yield frame

    def _put(self, frame):
        self.queue.put((self.channel, self.turn, self.count, frame))

    def _judge(self, pcm):
        c = self.channel
        if c.judge == self.turn:
            c.judge = None
            self.verdict = self.judge.ask(pcm) if self.judge else None
            if self.verdict is None:
                c.send(self.turn, "sound", score=-1)
        if self.verdict and self.verdict.done():
            verdict, self.verdict = self.verdict, None
            c.send(self.turn, "sound", score=-1 if verdict.exception() else verdict.result())

    def step(self, pcm, quiet_ms):
        """Core's message about the request once it is over, or False if Whisper should take it."""
        c = self.channel
        self._judge(pcm)
        reply = c.listened
        if reply and reply.get("session_id") == self.turn:
            c.listened = None
            if not isinstance(reply.get("text"), str) or reply.get("reason"):
                self.turn = None
                return False
            if reply["text"]:
                self._go_on(pcm, reply)
            else:
                self.turn = None
            return reply
        if c.failed or quiet_ms >= SILENT_MS:
            self.stop()
            return False
        return None

    def _go_on(self, pcm, reply):
        sound, ago = reply.get("sound"), reply.get("ago")
        unfinished = isinstance(sound, (int, float)) and 0 <= sound < .1
        self.until = monotonic() + (UNFINISHED if unfinished else MORE) - (ago / 1000 if type(ago) is int and 0 <= ago <= 20000 else 0)
        self.adding = True
        self.pcm = bytearray(pcm[-8 * 32000:])
        self.delayed = deque()
        self.recent = deque(maxlen=6)
        self.passing = self.going = self.since = self.judged = self.onset = self.near = 0
        self.gate = False

    def more(self, frame, audible):
        """Core's verdict about what they added, once there is one. Never makes the caller wait."""
        c, now = self.channel, monotonic()
        reply, going = c.more, c.going
        if reply and reply.get("session_id") == self.turn:
            c.more = self.turn = None
            self.adding = False
            return reply
        if going and going.get("session_id") == self.turn:
            c.going = None
            if going.get("on") is True and not self.going:
                self.since = now
            self.going = going.get("on") is True
        if self.going:
            self.judged = now + JUDGING
            if now - self.since > LONGEST:
                self.going = False
        if c.failed or not (now < self.until or self.going or now < self.judged):
            self.stop()
            return None
        self.held += frame
        for one in self._frames():
            level = loudness(one)
            before = sum(self.recent) >= 3
            self.recent.append(level > max(FAINTEST, self.peak * (TRAILING if now < self.passing else NEAR)))
            near = sum(self.recent) >= 3
            if near:
                self.near = now
                if not before:
                    self.onset = now
            if near and (now < self.until or self.going):
                self.passing = now + .7
            if audible and self.tap and self.gate != (now < self.passing):
                self.gate = not self.gate
                self.tap("gate", open=self.gate, level=round(level, 4), request=round(self.peak, 4))
            self.delayed.append((one, audible))
            while len(self.delayed) > (AHEAD if audible else 0):
                one, over = self.delayed.popleft()
                if over and now >= self.passing or not (now < self.until or self.going):
                    one = bytes(FRAME)
                self.pcm += one
                self._put(one)
        del self.pcm[:-8 * 32000]
        self._judge(self.pcm)
        return None

    def talking(self):
        """Whether an answer should wait for them, though not for long, in case it is somebody else."""
        now = monotonic()
        return self.adding and now < self.until + 1.5 and now - self.near < STOPPED and (
            self.going or now < self.until and now - self.onset < ONSET)

    def stop(self):
        self.adding = False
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
