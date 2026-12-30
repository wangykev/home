"""Speech to text for the turn trial: Google live as you talk, local Whisper after.

Google hears the audio only if --google was given. Keys never reach argv, logs or errors.
"""

import base64
from getpass import getpass
import json
import os
from pathlib import Path
from queue import Queue
import re
from threading import Thread
from time import monotonic, sleep

RATE = 16_000
MODEL = "gemini-transcribe-live-1"
URL = ("wss://generativelanguage.googleapis.com/ws/"
       "google.ai.generativelanguage.v1beta.GenerativeService.BidiGenerateContent")
BATCH = 1600  # 50 ms

# "…" marks where to stop for about a second.
PHRASES = (
    "Turn on the kitchen lights",
    "Volume down",
    "Turn on the … kitchen lights",
    "What's the weather tomorrow",
    "Kitchen lights on",
    "Set a timer for … ten minutes",
    "Turn off the bedroom lamp",
    "Give me a news rundown",
    "Remind me to … call the dentist tomorrow",
    "Set the lights to fifty percent",
    "What time is it in Tokyo",
    "What's the weather … in San Francisco",
    "Switch everything off",
    "Who won the Lakers game last night",
    "Turn off the lights … and lock the front door",
    "Add milk and eggs to my shopping list",
    "Make the living room warmer",
    "Can you … play something relaxing",
    "What is Apple's stock price",
    "Play some jazz in the living room",
)


def words(text):
    """Ignore case, punctuation and how the few numbers in PHRASES are written."""
    text = text.casefold().replace("'", "").replace("’", "").replace("%", " percent ")
    numbers = {"10": "ten", "50": "fifty"}
    return [numbers.get(word, word) for word in re.findall(r"[a-z0-9]+", text)]


def google_key():
    path = os.environ.get("VENUS_GEMINI_KEY_FILE")
    key = (Path(path).read_text(encoding="utf-8-sig") if path
           else getpass("Free-tier Gemini API key (hidden, this run only) › ")).strip()
    if not key or not key.isascii() or not key.isprintable():
        raise ValueError("No usable Gemini key")
    return key


class Google:
    """One turn on one connection. Open it before the mic so no words are lost."""

    def __init__(self, key, url=URL):
        from websockets.sync.client import connect
        self.key = key
        self.history = []   # (time, all text so far)
        self.final = self.interim = ""
        self.error = None
        self.batch = b""
        self.queue = Queue()
        self.link = None
        try:
            self.link = connect(url, additional_headers={"x-goog-api-key": key},
                                open_timeout=15, close_timeout=1).__enter__()
            self.link.send(json.dumps({"setup": {
                "model": f"models/{MODEL}",
                "generationConfig": {"responseModalities": ["TEXT"]},
                "inputAudioTranscription": {"languageCodes": ["en-US"]}}}))
            if "setupComplete" not in json.loads(self.link.recv(timeout=15)):
                raise RuntimeError("setup was not accepted")
        except Exception as error:
            self._fail(error)
            self.close()
            return
        Thread(target=self._send, daemon=True).start()
        Thread(target=self._receive, daemon=True).start()

    def _fail(self, error):
        if self.error is None:
            self.error = f"{type(error).__name__}: {error}".replace(self.key, "[key]")[:200]

    def feed(self, frame):
        """Never blocks. A slow network must not stall the microphone."""
        self.batch += frame
        if len(self.batch) >= BATCH:
            self.queue.put(self.batch)
            self.batch = b""

    def _send(self):
        try:
            while (pcm := self.queue.get()) is not None:
                self.link.send(json.dumps({"realtimeInput": {"audio": {
                    "data": base64.b64encode(pcm).decode(), "mimeType": "audio/pcm;rate=16000"}}}))
            self.link.send(json.dumps({"realtimeInput": {"audioStreamEnd": True}}))
        except Exception as error:
            self._fail(error)

    def _receive(self):
        try:
            for message in self.link:
                content = json.loads(message).get("serverContent", {})
                interim = content.get("interimInputTranscription", {}).get("text")
                final = content.get("inputTranscription", {}).get("text")
                if interim:
                    self.interim = interim
                if final:
                    self.final += final
                    self.interim = ""
                if interim or final:
                    self.history.append((monotonic(), self.final + self.interim))
        except Exception as error:
            self._fail(error)

    def finish(self):
        """End the audio and wait for the text to stop changing."""
        if self.error is None:
            if self.batch:
                self.queue.put(self.batch)
            self.queue.put(None)
            ended = monotonic()
            while self.error is None and monotonic() - ended < 5:
                latest = self.history[-1][0] if self.history else ended + 5
                if monotonic() - max(latest, ended) > 1:
                    break
                sleep(0.02)
        self.close()
        return self.text

    def close(self):
        self.queue.put(None)
        if self.link is not None:
            self.link.close()

    @property
    def text(self):
        return self.history[-1][1].strip() if self.history else ""

    def settled(self):
        """When the words first matched the final text and stayed that way."""
        at = None
        for when, text in reversed(self.history):
            if words(text) != words(self.text):
                break
            at = when
        return at


def whisper(worker, pcm):
    """The same local model and settings as Voice. Returns text and decoding ms."""
    from benchmark.tune import recognize
    text, delay, _, _ = recognize(worker, pcm, "medium", 4)
    return text, delay
