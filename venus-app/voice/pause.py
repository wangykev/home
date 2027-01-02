"""Ask Smart Turn whether a pause ends the request. It runs in its own process.

get-turn.sh installs it. Without it, or when it's slow, the silence timer decides alone.
"""

from concurrent.futures import ThreadPoolExecutor
from pathlib import Path
import struct
import subprocess

HERE = Path(__file__).resolve().parent
ASK_MS = 200       # Quiet before asking.
FINISHED_MS = 400  # Quiet that ends a request that sounds finished.
FINISHED = 0.5
UNFINISHED = 0.1
WINDOW = 8 * 16000 * 2  # Smart Turn hears the last 8 seconds.



def patience(score, words=None):
    """How much quiet ends the request, in ms. The same rules as room.js.

    words is what Core made of the text: how long it needs because more should
    follow, and how soon it may end because nothing is missing.
    """
    wait, ends = words or (0, 0)
    if score >= FINISHED:
        # Without the words yet, keep listening. They are needed before anything can happen.
        return wait or (FINISHED_MS if words else 2000)
    if ends and (ends <= 800 or score >= UNFINISHED):
        return ends
    return wait or (3000 if score < UNFINISHED else 2000)


def command(program="serve.py", model="smart-turn-v3.2-cpu.onnx"):
    """None when it isn't installed. A release has these files beside this one."""
    for folder in (HERE / "turn", HERE):
        for build in (HERE.parent / "build", HERE.parent.parent / "build"):
            python = build / "turn/venv/bin/python"
            if python.exists() and (folder / program).exists() and (folder / "models" / model).exists():
                return [str(python), "-B", str(folder / program)]
    return None


class Judge:
    """Never blocks the caller. A question it can't take gets None."""

    def __init__(self, command):
        self.child = subprocess.Popen(command, stdin=subprocess.PIPE, stdout=subprocess.PIPE,
                                      start_new_session=True)  # Ctrl+C is for Voice, which then closes this.
        self.pool = ThreadPoolExecutor(1, thread_name_prefix="venus-pause")
        self.last = self.pool.submit(self._line)  # "ready", once it has loaded.
        self.failed = False

    def _line(self):
        line = self.child.stdout.readline(64)
        if not line.endswith(b"\n"):
            if not self.failed:
                print("Smart Turn stopped. A fixed pause ends each request.", flush=True)
            self.failed = True
            raise RuntimeError("Smart Turn stopped")
        return line

    def _score(self, pcm):
        try:
            self.child.stdin.write(struct.pack("<I", len(pcm)) + pcm)
            self.child.stdin.flush()
        except OSError:
            pass  # The empty answer says so.
        return float(self._line())

    def ask(self, pcm):
        if self.failed or not self.last.done():
            return None
        self.last = self.pool.submit(self._score, bytes(pcm[-WINDOW:]))
        return self.last

    def close(self):
        self.failed = True
        self.child.kill()
        self.pool.shutdown()
        self.child.wait()


def judge():
    """Start it if it's installed."""
    run = command()
    if run is None:
        print("Smart Turn isn't installed, so a fixed pause ends each request. Run voice/get-turn.sh.", flush=True)
        return None
    return Judge(run)
