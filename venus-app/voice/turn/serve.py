"""Judge pauses for Core. Reads a little-endian uint32 byte count and that much
16 kHz mono S16_LE from stdin, and writes one score from 0 to 1 per line. Ends
when stdin closes. Nothing is stored."""

import struct
import sys

import numpy as np

from detect import RATE, WINDOW, SmartTurn


def main():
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
