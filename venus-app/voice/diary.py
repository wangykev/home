"""Save what happens during a test, so that it can be improved from real use.

session.py --save FOLDER writes:
  events.jsonl  each state change and message to and from Core, with the words
  sound/        each request, from 3 seconds before it until 8 seconds after.
                Left is what Venus hears, right is what she plays
  screen.txt    what the terminal showed
  health.csv    the Pi's temperature, load and memory, every 5 seconds
Everything stays in that folder. diary.py --about describes the computer.
"""

from array import array
from collections import deque
from datetime import datetime
import json
import os
from pathlib import Path
import platform
from queue import SimpleQueue
import subprocess
import sys
from threading import Lock, Thread
from time import monotonic
import wave

from main import FRAMES_PER_SECOND, SAMPLE_RATE, SAMPLES, WINDOW
from playback import RESERVE_MS

AFTER = 8 * FRAMES_PER_SECOND
BEFORE = 3 * FRAMES_PER_SECOND
MOST = 3 * 60 * 60 * FRAMES_PER_SECOND  # About 700 MB of sound.
NEARLY = .5  # A wake word score worth knowing about.


def read(path):
    try:
        return Path(path).read_text(errors="replace").strip("\0\n ")
    except OSError:
        return ""


def health():
    """Temperature in °C, load, MB of free memory and processor MHz. Blank if unknown."""
    heat, load = read("/sys/class/thermal/thermal_zone0/temp"), read("/proc/loadavg").split()
    free = [line.split()[1] for line in read("/proc/meminfo").splitlines() if line.startswith("MemAvailable")]
    speed = read("/sys/devices/system/cpu/cpu0/cpufreq/scaling_cur_freq")
    return [f"{int(heat) / 1000:.1f}" if heat else "", load[0] if load else "",
            int(free[0]) // 1024 if free else "", int(speed) // 1000 if speed else ""]


class Screen:
    """Also writes to a file what goes to the terminal."""

    def __init__(self, real, path):
        self.real, self.file = real, open(path, "a", encoding="utf-8")

    def write(self, text):
        self.file.write(text)
        return self.real.write(text)

    def flush(self):
        self.file.flush()
        self.real.flush()

    def __getattr__(self, name):
        return getattr(self.real, name)


class Diary:
    """The caller only queues. One thread writes, so the microphone never waits for the disk."""

    def __init__(self, folder):
        self.folder = Path(folder)
        (self.folder / "sound").mkdir(parents=True, exist_ok=True)
        self.began = monotonic()
        self.queue = SimpleQueue()
        self.before = deque(maxlen=BEFORE)
        self.lock = Lock()
        self.playing = bytearray()  # Not heard yet.
        self.silent = 0  # Frames until the player starts.
        self.left = 0  # Frames until the recording ends.
        self.frames = self.kept = self.clips = 0
        self.near = 0.0
        self.worker = Thread(target=self._write, name="venus-diary", daemon=True)
        self.worker.start()
        self.note("start", at=datetime.now().astimezone().isoformat(timespec="milliseconds"))

    def note(self, what, **more):
        self.queue.put(("event", {"ms": round(1000 * (monotonic() - self.began), 1), "what": what, **more}))

    def message(self, way, text):
        """One of Core's or Voice's messages. Sound isn't text, and is saved as sound."""
        try:
            data = json.loads(text)
        except ValueError:
            return
        self.note(way, **{"message": data})

    def frame(self, frame, state, score=None):
        """Every 10 ms of the microphone, in order."""
        self.frames += 1
        with self.lock:
            if self.silent:
                self.silent -= 1
                played = b""
            else:
                played = bytes(self.playing[:WINDOW.size])
                del self.playing[:WINDOW.size]
        both = frame, played
        if state != "IDLE" or played:
            if not self.left and self.kept < MOST:
                self.clips += 1
                name = f"{self.clips:03}.wav"
                self.queue.put(("open", name))
                self.note("sound", file=name, starts_ms_ago=10 * len(self.before))
                for old in self.before:
                    self.queue.put(("sound", old))
            self.left = AFTER
        if self.left and self.kept < MOST:
            self.kept += 1
            self.queue.put(("sound", both))
            self.left -= 1
            if not self.left or self.kept == MOST:
                self.left = 0
                self.queue.put(("close", None))
        self.before.append(both)
        if score is not None:
            if score > NEARLY:
                self.near = max(self.near, score)
            elif self.near:
                self.note("wake_score", peak=round(self.near, 3), state=state)
                self.near = 0.0
        if self.frames % (5 * FRAMES_PER_SECOND) == 1:
            self.queue.put(("health", round(monotonic() - self.began, 1)))

    def player(self, play):
        """The same player, but what it plays is saved too."""
        def start():
            sound, began = play(), False
            feed, stop = sound.feed, sound.stop

            def fed(pcm):
                nonlocal began
                with self.lock:
                    if not began or not self.playing:
                        self.silent = RESERVE_MS // 10
                    began = True
                    self.playing += pcm
                feed(pcm)

            def stopped():
                if not sound.done():
                    self.note("cut_off")
                with self.lock:
                    self.playing.clear()
                stop()

            sound.feed, sound.stop = fed, stopped
            return sound
        return start

    def _write(self):
        clip = None
        with (open(self.folder / "events.jsonl", "a", encoding="utf-8") as events,
              open(self.folder / "health.csv", "a", encoding="utf-8") as table):
            table.write("seconds,celsius,load,free_mb,mhz\n")
            while (item := self.queue.get()) is not None:
                kind, value = item
                try:
                    if kind == "event":
                        events.write(json.dumps(value, ensure_ascii=False) + "\n")
                        events.flush()
                    elif kind == "health":
                        table.write(",".join(map(str, [value, *health()])) + "\n")
                        table.flush()
                    elif kind == "open":
                        clip = wave.open(str(self.folder / "sound" / value), "wb")
                        clip.setparams((2, 2, SAMPLE_RATE, 0, "NONE", ""))
                    elif kind == "sound" and clip:
                        both = array("h", bytes(4 * SAMPLES))
                        both[0::2] = array("h", value[0])
                        both[1::2] = array("h", value[1].ljust(WINDOW.size, b"\0"))
                        clip.writeframesraw(both.tobytes())
                    elif kind == "close" and clip:
                        clip.close()
                        clip = None
                except (OSError, wave.Error) as error:  # A full disk mustn't stop Venus.
                    if clip:
                        clip = None
                    sys.stderr.write(f"Could not save part of the report ({error})\n")
            if clip:
                clip.close()

    def close(self):
        self.note("end")
        self.queue.put(None)
        self.worker.join(10)


def run(*command):
    try:
        out = subprocess.run(command, capture_output=True, text=True, timeout=10)
        return (out.stdout + out.stderr).strip() or "nothing"
    except (OSError, subprocess.SubprocessError) as error:
        return type(error).__name__


def about():
    """The computer and the ReSpeaker. No names, addresses or keys."""
    print("Time:", datetime.now().astimezone().isoformat(timespec="seconds"))
    print("Computer:", read("/proc/device-tree/model") or platform.machine())
    print("System:", platform.system(), platform.release(), platform.python_version())
    print("Processors:", os.cpu_count(), "| now °C, load, free MB, MHz:", *health())
    # 0x0 is good. Anything else means too little power or too much heat.
    print("Power and heat:", run("vcgencmd", "get_throttled"))
    print("Recording:", run("arecord", "-l"))
    print("Playing:", run("aplay", "-l"))
    try:
        from cancel import CONVERGED, DELAY, LEFT, RIGHT, VERSION, read as ask
        from ring import device
        with device() as dev:
            print("ReSpeaker firmware", ".".join(map(str, ask(dev, VERSION))),
                  "| echo cancelling", "has settled" if int.from_bytes(ask(dev, CONVERGED), "little") == 1 else "has NOT settled",
                  "| delay", int.from_bytes(ask(dev, DELAY), "little", signed=True),
                  "| left", ask(dev, LEFT).hex(), "right", ask(dev, RIGHT).hex())
    except Exception as error:  # Anything USB can do. The rest is still worth having.
        print(f"ReSpeaker couldn't be read: {type(error).__name__}: {error}")


if __name__ == "__main__":
    about()
