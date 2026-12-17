"""Offline Voice skeleton. No capture, playback or Core connection."""

from struct import Struct

# Proposed wire format: one 10 ms window of signed little-endian mono PCM.
SAMPLE_RATE = 16_000
WINDOW_MS = 10
WINDOW = Struct(f"<{SAMPLE_RATE * WINDOW_MS // 1000}h")


def main() -> None:
    print(f"Venus Voice offline | {WINDOW_MS} ms = {WINDOW.size} bytes | mic disabled")


if __name__ == "__main__":
    main()
