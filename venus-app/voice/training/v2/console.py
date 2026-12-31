"""Small standard-library terminal UI for the Pi collector."""

from contextlib import contextmanager
import math
import os
from select import select
import shutil
import sys
import termios

from main import SAMPLE_RATE, STEREO

BYTES_PER_SECOND = SAMPLE_RATE * 4


def styled(text, color="36"):
    if not sys.stdout.isatty() or "NO_COLOR" in os.environ or os.getenv("TERM") == "dumb":
        return text
    return f"\033[{color}m{text}\033[0m"


def width():
    return min(78, shutil.get_terminal_size().columns - 1)


def bar(done, total, size=12):
    filled = int(done * size / total)
    return styled("█" * filled, "32" if done == total else "36") + styled("░" * (size - filled), "90")


def heading(title):
    print("\n" + styled("  VENUS   /   V2", "1;36") + "    " + styled(title, "1"))
    print(styled("─" * width(), "90"))


def dashboard(split, rows):
    title = f"{split.upper()}    •    Mic disabled"
    compact = shutil.get_terminal_size().lines < 31
    if compact:
        print("\n" + styled("  VENUS   /   V2", "1;36") + "    " + styled(title, "1"))
    else:
        heading(title)
    saved = sum(row[1] for row in rows)
    target = sum(row[2] for row in rows)
    print(f"  {bar(saved, target, 20)}   {saved}/{target} saved   {saved/target:.1%}")
    cols = width()
    for index, (name, done, total, seconds, description) in enumerate(rows, 1):
        if not compact and index in (1, 11, 12):
            group = {1: "WAKE PHRASES", 11: "NEGATIVES", 12: "BACKGROUND ONLY"}[index]
            print("\n  " + styled(group, "1;35"))
        progress = f"  {bar(done, total, 8)}" if cols >= 52 else ""
        hint = f"  {description}" if cols >= 48 + len(description) else ""
        number = styled(f"{index:2}", "1;36")
        print(f"  {number}  {name:18}{progress}  {done:2}/{total:<2}  {seconds:2}s{hint}")


def choice(message, keys):
    while True:
        key = input(message).strip().lower()
        if key in keys:
            return key
        print(styled("  Choose one of the displayed options.", "33"))


def duration(label, default):
    while True:
        value = input(f"  {label} [{default}s] > ").strip()
        if not value:
            return default
        if value.isdecimal() and len(value) <= 2 and 1 <= int(value) <= 60:
            return int(value)
        print(styled("  Enter a whole number from 1 to 60.", "33"))


@contextmanager
def finish_key():
    """Read Enter only during capture. Keep Ctrl+C and restore SSH terminal echo."""
    if not sys.stdin.isatty():
        yield lambda: False
        return
    fd = sys.stdin.fileno()
    old = termios.tcgetattr(fd)
    quiet = old.copy()
    quiet[3] &= ~termios.ECHO

    def pressed():
        if not select([fd], [], [], 0)[0]:
            return False
        line = os.read(fd, 256)
        if not line:
            raise EOFError
        return line == b"\n"

    try:
        termios.tcsetattr(fd, termios.TCSANOW, quiet)
        yield pressed
    finally:
        # A late Enter must never silently accept the take.
        termios.tcsetattr(fd, termios.TCSAFLUSH, old)


def levels(pcm, limit):
    """One in-place line. Display peaks from the last 100 ms of both channels."""
    end = len(pcm) // STEREO.size * STEREO.size
    block = memoryview(pcm)[max(0, end - BYTES_PER_SECOND // 10):end].cast("h")
    size = 12 if width() >= 68 else 6
    meters = []
    for index, side in enumerate("LR"):
        peak = max(map(abs, block[index::2]), default=0)
        amount = min(60, max(0, 60 + 20 * math.log10(max(1, peak) / 32768)))
        meters.append(f"{side} " + (styled(" CLIP ".center(size), "1;31") if peak >= 32767
                                     else bar(amount, 60, size)))
    left = limit - len(pcm) / BYTES_PER_SECOND
    line = f"  {styled('REC', '1;31')}  {left:4.1f}s left   " + "   ".join(meters)
    print("\r" + line, end="", flush=True)
