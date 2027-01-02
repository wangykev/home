"""Foreground Voice v1 connection. Run --check for a synthetic turn with no mic."""

import argparse
import asyncio
from collections import deque
from contextlib import contextmanager
import json
import os
import random
import re
from threading import Event, Lock, Thread
from time import monotonic, sleep
from uuid import uuid4

from websockets.asyncio.client import connect
from websockets.exceptions import InvalidStatus, WebSocketException

BATCH = 1600
MAX_PENDING = 64  # Holds even the largest allowed pre-roll and onset burst.
MAX_SPEECH = 4 * 60 * 16000 * 2  # Core's limit for one spoken reply.
HELLO = {"type": "hello", "version": 1, "capabilities": ["pcm"], "muted": False, "available": True}
READY = {"type": "ready", "version": 1, "capabilities": ["pcm"]}


class LocalSocket(connect):
    # Never forward a credential or microphone stream to a redirected URL.
    def process_redirect(self, exc):
        return exc


def credentials():
    url = os.getenv("VENUS_CORE_WS", "ws://127.0.0.1:18100/ws/voice")
    match = re.fullmatch(r"ws://(127\.0\.0\.1|\[::1\]):([0-9]{1,5})/ws/voice", url)
    if not match or not 0 < int(match[2]) <= 65535:
        raise ValueError("VENUS_CORE_WS needs a loopback ws:// address, port and /ws/voice")
    token = os.getenv("VENUS_VOICE_TOKEN", "")
    if not re.fullmatch("[a-f0-9]{64}", token):
        raise ValueError("Set VENUS_VOICE_TOKEN to the same 64 lowercase hex characters as Core")
    return url, token


class Channel:
    """A fresh bounded mailbox for each handshake. Never reuse after disconnect."""

    def __init__(self, tap=None):
        self.tap = tap  # Gets each message that isn't sound, for a test report.
        self.lock = Lock()
        self.pending = deque()
        self.failed = False
        self.close_code = None
        self.reply = None
        self.turn = None
        self.speaking = None  # The turn that incoming audio belongs to.
        self.speech = bytearray()
        self.speech_end = None
        self.words = None  # Core's latest answer about a pause.
        self.ringing = False  # A timer is ringing in Core.
        self.listens = False  # Core can hear a request as it is spoken.
        self.listened = None  # What it heard, or why it couldn't.
        self.judge = None  # The request whose pause it wants judged.
        self.more = None  # What they added to a request, once Core has judged it.
        self.going = None  # Whether they seem to be adding something.
        self.line = None  # Said before an answer that takes a while.
        self.spoke = None  # The turn that self.speech belongs to.
        self.wake = False  # Somebody pressed the page's button.
        self.notices = deque()  # Reminders to say when nobody is talking.
        self.notice = None  # The one whose sound is arriving.

    def send(self, turn, kind, **fields):
        with self.lock:
            if self.failed:
                return
            if kind == "reset":
                # A finished answer still counts, and carries its timings.
                self.pending = deque(item for item in self.pending if item[1] == "played")
                self.turn = self.reply = self.speech_end = self.spoke = self.line = None
                self.speech.clear()
            elif kind in ("wake", "ask"):
                self.turn, self.reply = turn, None
            elif kind == "cancel":
                # Preserve the wake before its cancel even if neither has left yet.
                self.pending = deque(item for item in self.pending
                                     if item[0] != turn or item[1] == "wake")
            if len(self.pending) >= MAX_PENDING:
                self.failed = True
                self.pending.clear()
                return
            data = kind if isinstance(kind, bytes) else json.dumps(
                {"type": kind, "session_id": turn, **fields})
            self.pending.append((turn, kind, data, monotonic()))

    def start(self, turn, reason):
        self.send(turn, "audio_start", reason=reason, format="S16_LE", rate_hz=16000, channels=1)

    def take(self):
        with self.lock:
            if self.failed:
                raise ConnectionError("output overflow")
            if self.pending:
                _, _, data, queued = self.pending.popleft()
                if self.tap and isinstance(data, str):
                    self.tap("to_core", data)
                if monotonic() - queued > 1:
                    raise TimeoutError("stalled output")
                return data
        return None

    def receive(self, raw):
        if isinstance(raw, bytes):
            with self.lock:
                held = self.notice["pcm"] if self.notice else self.speech
                if self.speaking is None or len(raw) % 2 or len(held) + len(raw) > MAX_SPEECH:
                    raise ValueError("unexpected Core audio")
                if self.notice:
                    held += raw
                    return
                if self.speaking == self.turn:  # Otherwise it's the rest of a dropped reply.
                    self.speech += raw
            return
        reply = json.loads(raw)
        if self.tap:
            self.tap("from_core", raw)
        if not isinstance(reply, dict) or reply.get("type") not in ("cancelled", "cancel", "done", "tts_end", "ringing", "words", "listened", "judge", "more", "going", "wait", "notice", "wake", "ignored"):
            raise ValueError("unexpected Core response")
        if reply["type"] == "ringing":
            self.ringing = reply.get("on") is True
            return
        if reply["type"] == "words":
            self.words = reply
            return
        if reply["type"] == "listened":
            self.listened = reply
            return
        if reply["type"] == "judge":
            self.judge = reply.get("session_id")
            return
        if reply["type"] == "more":
            self.more = reply
            return
        if reply["type"] == "ignored":
            return  # Only for a test report.
        if reply["type"] == "wake":
            self.wake = True
            return
        if reply["type"] == "going":
            self.going = reply
            return
        turn = reply.get("session_id")
        with self.lock:
            if reply["type"] == "tts_end":
                if turn is None or turn != self.speaking:
                    raise ValueError("unexpected end of speech")
                self.speaking = None
                if self.notice:
                    self.notice["done"] = True
                    self.notice = None
                elif self.line and self.line.get("going"):
                    self.line["going"] = False  # The answer is still to come.
                elif turn == self.turn:
                    self.speech_end = reply
                return
            if reply["type"] == "notice":
                self.notice = {"text": reply.get("answer"), "pcm": bytearray(), "done": False, "at": monotonic()}
                self.notices.append(self.notice)
                self.speaking = turn
                return
            if reply["type"] == "wait":
                self.line = dict(reply, going=True)
            if reply["type"] == "wait" or reply.get("speech") is True:
                self.speaking = turn
                self.speech_end = None
                if self.spoke != turn:  # An answer carries on from the line before it.
                    self.speech.clear()
                    self.spoke = turn
            if reply["type"] == "wait":
                return
            if self.turn and self.turn == turn:
                self.reply = reply

    def audio(self, turn):
        """Return the PCM that arrived since the last call, and tts_end once it's all here."""
        with self.lock:
            if self.turn != turn:
                return b"", None
            pcm = bytes(self.speech)
            self.speech.clear()
            return pcm, self.speech_end

    def reminder(self, notice):
        """The same for a notice. A lost connection ends it."""
        with self.lock:
            pcm = bytes(notice["pcm"])
            notice["pcm"].clear()
            return pcm, notice["done"] or self.failed

    def judged(self, turn):
        """Core's (wait, ends) in ms for the words sent as this turn, or None before it answers."""
        reply = self.words
        if not reply or reply.get("session_id") != turn:
            return None
        return tuple(ms if type(ms) is int and 0 <= ms <= 5000 else 0 for ms in (reply.get("wait"), reply.get("ends")))

    def result(self, turn):
        with self.lock:
            if self.reply and self.turn == turn:
                reply, self.reply = self.reply, None
                return reply
        return None

    def drop(self, close_code=None):
        with self.lock:
            self.failed = True
            self.ringing = False
            self.notices.clear()
            self.close_code = close_code
            self.pending.clear()
            self.reply = None
            self.speech.clear()


class Link:
    """Only this worker touches the socket. Capture never waits on network I/O."""

    def __init__(self, speech=None, spoken=False, keep=False, ring=False):
        self.url, self.token = credentials()
        self.speech = speech
        self.wanted = spoken  # Ask for spoken replies.
        self.spoken = spoken  # False if Core has no voice.
        self.ring = ring  # Ask to hear about ringing timers.
        self.keep = keep  # Outlast Core restarts, and start without it.
        self.channel = None
        self.tap = None
        self.stop = Event()
        self.started = Event()
        self.error = "Core handshake timed out. Check the tunnel and port."

    async def pump(self, ws, channel):
        while True:
            while (data := channel.take()) is not None:
                await asyncio.wait_for(ws.send(data), 1)
            if self.stop.is_set():
                return
            try:
                raw = await asyncio.wait_for(ws.recv(), 0.02)
            except TimeoutError:
                continue
            channel.receive(raw)

    async def run(self):
        delay = 0.25
        problem = None
        profile = {"speech": self.speech} if self.speech else {}
        if self.speech == "gemini":
            hello = {"type": "hello", "version": 1, "capabilities": ["text"] + ["tts"] * self.wanted + ["ring"] * self.ring + ["listen"]}
            ready = dict(hello, type="ready")
            label = "text v1 | active transcripts to Core"
        else:
            hello, ready = HELLO | profile, READY | profile
            label = "PCM v1 | " + (f"manual · {self.speech}" if self.speech else "waiting for a fresh wake")
        while not self.stop.is_set():
            try:
                async with LocalSocket(
                    self.url, additional_headers={"Authorization": "Bearer " + self.token},
                    proxy=None, compression=None, open_timeout=2, close_timeout=0.5,
                    ping_interval=3, ping_timeout=3, max_size=8192, max_queue=4, write_limit=8192,
                ) as ws:
                    await asyncio.wait_for(ws.send(json.dumps(hello)), 1)
                    raw = await asyncio.wait_for(ws.recv(), 3)
                    reply = json.loads(raw) if isinstance(raw, str) else None
                    got = reply.get("capabilities") if isinstance(reply, dict) else None
                    # Core may have no voice, or nobody to listen along.
                    if not isinstance(got, list) or reply != dict(ready, capabilities=[
                            c for c in ready["capabilities"] if c in got or self.speech != "gemini" or c not in ("tts", "listen")]):
                        raise ValueError("incompatible ready")
                    self.spoken = self.wanted and "tts" in got
                    delay, problem = 0.25, None
                    channel = Channel(self.tap)
                    channel.listens = "listen" in got
                    self.channel = channel
                    print(f"Core ready | {label}", flush=True)
                    self.started.set()
                    try:
                        await self.pump(ws, channel)
                    finally:
                        self.channel = None
                        channel.drop(ws.close_code)
            except (OSError, WebSocketException, ValueError) as error:
                if self.stop.is_set():
                    return
                if self.speech and not self.keep:
                    # A recognition trial stops on disconnect. Never replay an old turn.
                    self.error = "Speech connection failed. Check the Core profile and tunnel."
                    self.started.set()
                    return
                if isinstance(error, InvalidStatus) and error.response.status_code in (401, 403, 404):
                    self.error = "Core rejected Voice. Check the development server and token."
                    if not self.started.is_set() and not self.keep:
                        self.started.set()
                        return
                    reason = self.error
                else:
                    reason = f"Core disconnected ({type(error).__name__})"
                if reason != problem:  # Core can be away for hours. Say it once.
                    print(f"{reason} | retrying", flush=True)
                    problem = reason
                await asyncio.sleep(random.uniform(delay / 2, delay))
                delay = min(delay * 2, 3)


@contextmanager
def connected(speech=None, spoken=False, keep=False, ring=False):
    link = Link(speech, spoken, keep, ring)
    thread = Thread(target=lambda: asyncio.run(link.run()), name="venus-core", daemon=True)
    thread.start()
    try:
        if (not link.started.wait(6) or link.channel is None) and not keep:
            raise RuntimeError(link.error)
        yield link
    finally:
        link.stop.set()
        thread.join(timeout=6)


def check_reconnect(link):
    """Exercise Core's protocol guard and the real worker's recovery path."""
    old = link.channel
    sleep(1)
    if old is None or old is not link.channel or old.failed:
        raise RuntimeError("Lost Core while idle")
    # Send a malformed *control* frame. Never send even synthetic PCM while idle.
    print("Testing recovery | expecting Core to close on an orphan audio_end", flush=True)
    old.send(uuid4().hex, "audio_end")
    deadline = monotonic() + 6
    while monotonic() < deadline:
        fresh = link.channel
        if old.failed and fresh is not None and fresh is not old:
            if old.close_code != 1008:
                raise RuntimeError("Unexpected disconnect instead of a policy rejection")
            print("PASS | idle connection rejected an out-of-order event | reconnected", flush=True)
            return
        sleep(0.01)
    raise RuntimeError("Expected a disconnect and a fresh Core handshake")


def check(link):
    """Use the same transport as a live session, entirely with generated silence."""
    channel = link.channel
    sleep(1)
    if channel is None or channel is not link.channel or channel.failed:
        raise RuntimeError("Lost Core before the synthetic turn")
    for cancel in (False, True):
        turn = uuid4().hex
        channel.send(turn, "wake", reason="wake_word")
        if cancel:
            channel.send(turn, "cancel", reason="stop")
        else:
            channel.start(turn, "wake_word")
            channel.send(turn, bytes(BATCH))
            channel.send(turn, bytes(320))
            channel.send(turn, "audio_end")
        deadline = monotonic() + 3
        while not (reply := channel.result(turn)):
            if channel.failed or monotonic() >= deadline:
                raise RuntimeError("Core check interrupted")
            sleep(0.01)
        expected = {"type": "cancelled" if cancel else "done", "session_id": turn}
        if not cancel:
            expected["audio_bytes"] = 1920
        if reply != expected:
            raise RuntimeError("Unexpected Core acknowledgement")
    print("PASS | synthetic 1920 bytes | cancellation acknowledged | mic off")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--check", action="store_true", required=True)
    parser.add_argument("--reconnect", action="store_true", help="test recovery before the turn")
    args = parser.parse_args()
    try:
        with connected() as link:
            if args.reconnect:
                check_reconnect(link)
            check(link)
    except (ValueError, RuntimeError) as error:
        parser.error(str(error))
