"""Foreground Pi transcription. Press Enter to start, pause to finish."""

import argparse
from contextlib import closing
from pathlib import Path
import sys

import yaml

from benchmark.score import RATE, read_clips
from benchmark.tune import MODES, recognize, resident, trial
from endpoint import NoSpeech, TurnLimit, capture_seconds, speech_frames
from main import CaptureBuffer, WINDOW, capture
from voice_config import default_config, endpoint_settings


def record(config):
    def gap():
        raise RuntimeError("Capture interrupted. Turn discarded.")

    audio = config["audio"]
    buffer = CaptureBuffer(audio["channel"])
    print("● Speak now  ·  Ctrl+C to stop", flush=True)
    try:
        stream = capture(buffer, audio["device"], capture_seconds(config), on_gap=gap)
        with closing(stream):
            return b"".join(speech_frames(stream, config))
    finally:
        buffer.reset()
        print(("\r\033[K" if sys.stdout.isatty() else "") + "Mic off", flush=True)


def session(worker, config, mode, threads):
    while True:
        choice = input("\nMic off  ·  Enter to speak  ·  q to quit  › ").strip().lower()
        if choice == "q":
            return
        if choice:
            continue
        try:
            pcm = record(config)
        except (NoSpeech, TurnLimit) as error:
            print(error)
            continue
        # ALSA has already closed. Only complete utterances reach Whisper.
        duration = len(pcm) / RATE
        text, delay, _, _ = recognize(worker, pcm, mode, threads)
        del pcm
        print(f"Audio {duration:.2f}s  ·  Whisper {delay:.0f} ms\nYou said  ›  {text or '[no text]'}")


def check(worker, config, mode, threads):
    """Replay synthetic speech with leading and trailing quiet through the real VAD."""
    clips = []
    for label, pcm in read_clips():
        padded = bytes(RATE // 2) + pcm + bytes(2 * RATE)
        frames = (padded[i:i + WINDOW.size] for i in range(0, len(padded) - WINDOW.size + 1, WINDOW.size))
        turn = b"".join(speech_frames(frames, config, display=False))
        clips.append((label, turn))
    print(f"Detected {len(clips)} turns  ·  mic off")
    trial(worker, clips, mode, threads)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    action = parser.add_mutually_exclusive_group(required=True)
    action.add_argument("--mic", action="store_true", help="prompt for each real turn")
    action.add_argument("--check", action="store_true", help="read synthetic test clips from stdin")
    parser.add_argument("--config", type=Path, default=default_config())
    parser.add_argument("--silence-ms", type=int, help="override the end pause in 10 ms steps")
    parser.add_argument("--min-dbfs", type=int, help="override the speech level floor")
    parser.add_argument("--mode", choices=MODES, default="medium")
    parser.add_argument("--threads", type=int, choices=range(1, 5), default=4)
    args = parser.parse_args()
    config = endpoint_settings(args.config, args.silence_ms, args.min_dbfs, alsa=True)
    timing = config["conversation"]
    print(f"Whisper {args.mode} {args.threads}t  ·  {config['audio']['channel']}  ·  "
          f"pause {config['speech']['silence_timeout_ms']} ms  ·  "
          f"wait {timing['no_speech_timeout_ms']/1000:g}s  ·  cap {timing['max_speech_seconds']}s")
    with resident() as worker:
        run = session if args.mic else check
        run(worker, config, args.mode, args.threads)


if __name__ == "__main__":
    try:
        main()
    except (KeyboardInterrupt, EOFError):
        print("\nStopped")
    except (RuntimeError, OSError, ValueError, yaml.YAMLError) as error:
        raise SystemExit(str(error))
