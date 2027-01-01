"""Hear voices for Core, even with a fan or music on. Reads a little-endian
uint32 that names who is listening and 32 ms of 16 kHz mono S16_LE from stdin,
and writes how likely it is a voice, from 0 to 1. Nothing is stored."""

from collections import OrderedDict
import struct
import sys

import numpy as np

from detect import CHUNK, Silero
from serve import full_speed

MOST = 16  # Listeners remembered at once.


def main():
    full_speed()
    model, kept = Silero(), OrderedDict()
    model(np.zeros(CHUNK, np.float32))  # The first run is slower.
    print("ready", flush=True)
    while len(head := sys.stdin.buffer.read(4)) == 4:
        who, = struct.unpack("<I", head)
        data = sys.stdin.buffer.read(CHUNK * 2)
        if len(data) < CHUNK * 2:
            return
        model.reset()
        if who in kept:
            model.state, model.context = kept.pop(who)
        print(f"{model(np.frombuffer(data, '<i2').astype(np.float32) / 32768):.3f}", flush=True)
        kept[who] = model.state, model.context
        if len(kept) > MOST:
            kept.popitem(last=False)


if __name__ == "__main__":
    main()
