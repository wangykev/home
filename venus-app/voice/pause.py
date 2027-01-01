"""Ask Smart Turn whether a pause ends the request. It runs in its own process.

get-turn.sh installs it. Without it, or when it's slow, the silence timer decides alone.
"""

from concurrent.futures import ThreadPoolExecutor
from pathlib import Path
import re
import struct
import subprocess

HERE = Path(__file__).resolve().parent
ASK_MS = 200       # Quiet before asking.
FINISHED_MS = 400  # Quiet that ends a request that sounds finished.
UNSURE_MS = 1500   # And one that doesn't.
FINISHED = 0.5
WINDOW = 8 * 16000 * 2  # Smart Turn hears the last 8 seconds.


# Nobody ends a request with these. core/turn.go has the browser's fuller version.
OPEN = set("""the a an my your our their and or but because if um uh than very every of for to with from
about between into until by is are was were am does did do should could would can will i we in at on""".split())
WHOLE = {"come on", "go on", "turn it on", "turn them on", "turn that on", "turn this on", "log in", "what can i do"}
STARTS = set("""set a timer|set an alarm|remind me|what about|how about|what's|who's|how many|how much|play|open|hey venus
turn on|turn off|put on|put the word|tell me|set the|can you|could you|would you|how do you|i need|i want|one second|hold on|wait""".replace("\n", "|").split("|"))


def goes_on(text):
    """Whether the words so far need more after them."""
    said = re.findall(r"[a-z0-9']+", text.lower().replace("’", "'"))
    line = " ".join(said)
    if not said or line in STARTS or text.rstrip().endswith(("...", "…", "-", ",")):
        return True
    # "Turn the lights on" and "is the heating on" are whole. "Put dinner on" isn't worth a cut-off.
    if said[-1] in ("on", "in") and (line in WHOLE or said[0] in ("turn", "switch", "is", "are", "keep", "leave")) and len(said) > 2:
        return False
    return said[-1] in OPEN and line not in WHOLE


def command():
    """None when it isn't installed. A release has these files beside this one."""
    for folder in (HERE / "turn", HERE):
        for build in (HERE.parent / "build", HERE.parent.parent / "build"):
            python = build / "turn/venv/bin/python"
            if python.exists() and (folder / "serve.py").exists() and (folder / "models/smart-turn-v3.2-cpu.onnx").exists():
                return [str(python), "-B", str(folder / "serve.py")]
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
