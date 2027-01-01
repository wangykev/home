"""Judge pauses for Core. Reads a little-endian uint32 byte count and that much
16 kHz mono S16_LE from stdin, and writes one score from 0 to 1 per line. Ends
when stdin closes. Nothing is stored."""

import ctypes
import struct
import sys

import numpy as np

from detect import RATE, WINDOW, SmartTurn


def full_speed():
    """Stop Windows from slowing this down for having no window. Core can't,
    because a venv's python.exe only launches the real one."""
    if sys.platform == "win32":
        kernel = ctypes.WinDLL("kernel32")
        kernel.GetCurrentProcess.restype = ctypes.c_void_p
        state = (ctypes.c_ulong * 3)(1, 1, 0)  # Version, take charge of execution speed, don't throttle.
        kernel.SetProcessInformation(ctypes.c_void_p(kernel.GetCurrentProcess()), 4, state, ctypes.sizeof(state))


def main():
    full_speed()
    judge = SmartTurn(threads=4)
    judge(np.zeros(RATE))  # The first run is slower.
    print("ready", flush=True)
    while head := sys.stdin.buffer.read(4):
        size, = struct.unpack("<I", head)
        if size > WINDOW * 2:
            sys.exit("Too much audio.")
        pcm = np.frombuffer(sys.stdin.buffer.read(size), "<i2").astype(np.float32) / 32768
        print(f"{judge(pcm):.3f}", flush=True)


if __name__ == "__main__":
    main()
