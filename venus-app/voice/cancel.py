"""Hear how well the ReSpeaker removes its own music from the mic.

Plays a WAV file while you talk, and records both sides at once: what Venus
would hear, and one raw mic. The recordings stay in the folder you name.
Changed settings are put back, and nothing is saved in the ReSpeaker.
"""

import argparse
from array import array
from contextlib import contextmanager
from pathlib import Path
import subprocess
import sys
from time import sleep
import wave

from main import SAMPLE_RATE
from playback import DEFAULT_SPEAKER
from ring import TIMEOUT_MS, device

# Resource, command, bytes. From Seeed's xvf_host.py.
VERSION = 48, 0, 3
CONVERGED = 33, 3, 4
LEFT = 35, 15, 2
RIGHT = 35, 19, 2
DELAY = 35, 26, 4
CLEANED, RAW_MIC = bytes([8, 0]), bytes([1, 0])  # Category and source.


def read(dev, setting):
    resource, command, size = setting
    for _ in range(50):
        data = bytes(dev.ctrl_transfer(0xC0, 0, command | 0x80, resource, size + 1, TIMEOUT_MS))
        if data and data[0] == 64:  # Busy
            sleep(0.01)
            continue
        if len(data) != size + 1 or data[0] != 0:
            raise RuntimeError(f"Unexpected answer to {resource}/{command}: {data.hex()}")
        return data[1:]
    raise RuntimeError("The ReSpeaker stayed busy")


def write(dev, setting, value):
    resource, command, size = setting
    if len(value) != size or dev.ctrl_transfer(0x40, 0, command, resource, value, TIMEOUT_MS) != size:
        raise RuntimeError(f"Could not write {resource}/{command}")


@contextmanager
def borrowed(dev, changes):
    """Read everything before changing anything, and put it back afterwards."""
    before = [(setting, read(dev, setting)) for setting, _ in changes]
    try:
        for setting, value in changes:
            write(dev, setting, value)
        yield
    finally:
        failed = False
        for setting, value in before:
            try:
                write(dev, setting, value)
                failed |= read(dev, setting) != value
            except (OSError, RuntimeError):
                failed = True
        if failed:
            print("Could not put a setting back. Unplug the ReSpeaker and plug it in again.", file=sys.stderr)
        else:
            print("ReSpeaker settings restored")


def save(path, samples):
    """Make both clips equally loud, so only music against voice differs."""
    peak = max(max(samples, default=0), -min(samples, default=0))
    if peak == 0:
        raise RuntimeError("The mic recorded silence. Is something else using it, or is it muted?")
    scale = 28000 / peak
    with wave.open(str(path), "wb") as out:
        out.setparams((1, 2, SAMPLE_RATE, 0, "NONE", ""))
        out.writeframes(array("h", (round(s * scale) for s in samples)).tobytes())


def record(dev, music, seconds, settle, speaker, mic):
    player = subprocess.Popen(["aplay", "-q", "-D", speaker, str(music)])
    try:
        print(f"Music is playing. Stay quiet for {settle} seconds.", flush=True)
        sleep(settle)
        works = int.from_bytes(read(dev, CONVERGED), "little") == 1
        if player.poll() is not None:
            raise RuntimeError(f"The music stopped early. Use a file longer than {settle + seconds} seconds.")
        print(f"Now talk normally for {seconds} seconds.", flush=True)
        pcm = subprocess.run(
            ["arecord", "-q", "-D", mic, "-t", "raw", "-f", "S16_LE", "-r", str(SAMPLE_RATE), "-c", "2", "-d", str(seconds)],
            stdout=subprocess.PIPE, check=True, timeout=seconds + 10).stdout
        if player.poll() is not None:
            raise RuntimeError(f"The music stopped early. Use a file longer than {settle + seconds} seconds.")
        return works, array("h", pcm[:len(pcm) // 4 * 4])
    finally:
        player.terminate()
        player.wait()


def main():
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("music", type=Path, help="a WAV file of at least 25 seconds")
    parser.add_argument("--seconds", type=int, default=15, choices=range(5, 61), metavar="5-60")
    parser.add_argument("--settle", type=int, default=10, choices=range(5, 31), metavar="5-30", help="music before you talk")
    parser.add_argument("--delay", type=int, choices=range(-64, 257), metavar="-64-256",
                        help="try another timing for this run, such as -32 on 48 kHz firmware")
    parser.add_argument("--folder", type=Path, default=Path("cancel-test"))
    parser.add_argument("--speaker", default=DEFAULT_SPEAKER)
    parser.add_argument("--mic", default=DEFAULT_SPEAKER)
    args = parser.parse_args()
    if not args.music.is_file():
        parser.error(f"There is no file {args.music}")
    changes = [(LEFT, CLEANED), (RIGHT, RAW_MIC)]
    if args.delay is not None:
        changes.append((DELAY, args.delay.to_bytes(4, "little", signed=True)))
    try:
        with device() as dev:
            print("Firmware " + ".".join(map(str, read(dev, VERSION))))
            with borrowed(dev, changes):
                print(f"Timing {int.from_bytes(read(dev, DELAY), 'little', signed=True)}")
                works, both = record(dev, args.music, args.seconds, args.settle, args.speaker, args.mic)
        args.folder.mkdir(parents=True, exist_ok=True)
        for name, samples in ("cleaned", both[0::2]), ("raw", both[1::2]):
            save(args.folder / f"{name}.wav", samples)
    except FileNotFoundError:
        parser.exit(1, "aplay or arecord is missing. Install alsa-utils on the Pi.\n")
    except KeyboardInterrupt:
        return 130
    except (OSError, RuntimeError, subprocess.SubprocessError) as error:
        parser.exit(1, f"{error}\n")
    print("Cancelling: " + ("working" if works else "NOT working. On 48 kHz firmware, try --delay -32"))
    print(f"Listen to {args.folder / 'raw.wav'}, then {args.folder / 'cleaned.wav'}")
    return 0


if __name__ == "__main__":
    sys.exit(main())
