"""Manual Mac transcription. No wake detector, device commands or playback."""

import argparse
from contextlib import closing
import os
from select import select
import subprocess
import sys
from time import monotonic, sleep
from uuid import uuid4

import webrtcvad
import yaml

from core_link import BATCH, connected
from endpoint import NoSpeech, TurnLimit, capture_seconds, speech_frames
from main import SAMPLE_RATE, WINDOW
from voice_config import default_config, endpoint_settings

BYTES_PER_SECOND = SAMPLE_RATE * 2


def microphone(seconds):
    """Read bounded mono PCM from the default Mac microphone, through a pipe."""
    cmd = ["ffmpeg", "-nostdin", "-v", "error", "-f", "avfoundation", "-i", "none:default",
           "-t", str(seconds), "-ar", str(SAMPLE_RATE), "-ac", "1",
           "-flush_packets", "1", "-f", "s16le", "pipe:1"]
    print(f"Opening Mac mic for up to {seconds}s  ·  Ctrl+C to cancel", flush=True)
    with subprocess.Popen(cmd, stdout=subprocess.PIPE, bufsize=0) as proc:
        try:
            fd = proc.stdout.fileno()
            deadline = monotonic() + seconds + 8
            pending = bytearray()
            while True:
                timeout = deadline - monotonic()
                if timeout <= 0 or not select([fd], [], [], timeout)[0]:
                    raise RuntimeError("Mic timed out. Check Terminal microphone permission.")
                chunk = os.read(fd, BATCH - len(pending))
                if not chunk:
                    break
                pending.extend(chunk)
                if len(pending) == BATCH:
                    yield bytes(pending)
                    pending.clear()
            if proc.wait(timeout=2):
                raise RuntimeError("Mac capture failed. Check microphone permission and input.")
            if pending:
                yield bytes(pending)
        finally:
            if proc.poll() is None:
                proc.kill()
            print(("\r\033[K" if sys.stdout.isatty() else "") + "Mic off", flush=True)


def utterance(source, config, channel):
    """Convert Mac input to inference frames and repack the result for Core."""
    def frames():
        for chunk in source:
            if channel.failed:
                raise RuntimeError("Core disconnected during capture")
            for offset in range(0, len(chunk) - WINDOW.size + 1, WINDOW.size):
                yield chunk[offset:offset + WINDOW.size]

    pending = bytearray()
    for frame in speech_frames(frames(), config):
        pending.extend(frame)
        if len(pending) == BATCH:
            yield bytes(pending)
            pending.clear()
    if pending:
        yield bytes(pending)


def auto_capture(channel, config):
    # Close FFmpeg before the iterator ends and audio_end triggers recognition.
    with closing(microphone(capture_seconds(config))) as source:
        yield from utterance(source, config, channel)


def transcribe(channel, chunks, *, auto=False):
    """Complete exactly one turn. Discard partial capture on interruption."""
    if channel is None or channel.failed:
        raise RuntimeError("Core connection lost before capture")
    turn = uuid4().hex
    sent = voiced = 0
    # A permissive silence guard only. Never trim audio or depend on wake tuning.
    vad = None if auto else webrtcvad.Vad(1)
    try:
        for chunk in chunks:
            if channel.failed:
                raise RuntimeError("Core disconnected during capture")
            if not 0 < len(chunk) <= BATCH or len(chunk) % 2 or sent + len(chunk) > 20 * BYTES_PER_SECOND:
                raise ValueError("Invalid PCM input")
            if not sent:
                channel.send(turn, "wake", reason="manual")
                channel.start(turn, "manual")
            channel.send(turn, chunk)
            sent += len(chunk)
            if auto:
                continue  # The endpoint detector already validated and displayed this audio.
            for offset in range(0, len(chunk) - WINDOW.size + 1, WINDOW.size):
                voiced += vad.is_speech(chunk[offset:offset + WINDOW.size], SAMPLE_RATE)
            if sys.stdout.isatty() and len(chunk) == BATCH:
                peak = max(map(abs, WINDOW.unpack_from(chunk)))
                bars = max(0, peak.bit_length() - 5)
                meter = f"● {sent / BYTES_PER_SECOND:4.1f}s  {'▰' * bars:<11}  "
                print(f"\r\033[K{meter}Speak now", end="", flush=True)
        if not sent or (not auto and voiced < 3):
            raise NoSpeech("No speech detected. Check the Mac microphone input.")
        print("Transcribing locally…", flush=True)
        ended = monotonic()
        channel.send(turn, "audio_end")
        deadline = monotonic() + 28
        while not (result := channel.result(turn)):
            if channel.failed or monotonic() >= deadline:
                raise RuntimeError("Transcription interrupted or timed out")
            sleep(0.02)
    except (Exception, KeyboardInterrupt):
        if sent:
            channel.send(turn, "cancel", reason="stop")
        raise
    if result.get("reason") == "no_speech":
        raise NoSpeech("No speech recognized. Try again closer to the microphone.")
    if result.get("reason") == "timeout":
        raise RuntimeError("Local Whisper timed out.")
    text = result.get("transcript")
    if (result["type"] != "done" or result.get("audio_bytes") != sent
            or not isinstance(text, str) or not text.strip() or not text.isprintable()):
        raise RuntimeError("Recognition failed. Check the local speech model.")
    if auto:
        print(f"Audio {sent / BYTES_PER_SECOND:.2f}s  ·  Final after mic off {(monotonic() - ended) * 1000:.0f} ms")
    return text


def next_turn(prompt):
    while True:
        choice = input(f"\nMic off  ·  {prompt}  ·  q to quit  › ").strip().lower()
        if choice in ("", "q"):
            return choice == ""


def auto_session(config):
    speech, timing = config["speech"], config["conversation"]
    print(f"Local Whisper  ·  end after {speech['silence_timeout_ms']} ms quiet  ·  "
          f"wait {timing['no_speech_timeout_ms'] / 1000:g}s  ·  cap {timing['max_speech_seconds']}s")
    while next_turn("Enter to speak"):
        try:
            # Whisper accepts a single completed turn per authenticated connection.
            with connected(speech="whisper") as link, closing(auto_capture(link.channel, config)) as chunks:
                text = transcribe(link.channel, chunks, auto=True)
            print(f"You said  ›  {text}")
        except (NoSpeech, TurnLimit) as error:
            print(error)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    mode = parser.add_mutually_exclusive_group(required=True)
    mode.add_argument("--seconds", type=int, choices=range(1, 16), metavar="1–15")
    mode.add_argument("--auto", action="store_true", help="end each Whisper turn on a pause")
    parser.add_argument("--silence-ms", type=int, help="temporary pause override for --auto")
    parser.add_argument("--min-dbfs", type=int, help="temporary level override for --auto")
    args = parser.parse_args()
    if not args.auto and (args.silence_ms is not None or args.min_dbfs is not None):
        parser.error("--silence-ms and --min-dbfs require --auto")
    try:
        if args.auto:
            auto_session(endpoint_settings(default_config(), args.silence_ms, args.min_dbfs))
            return 0
        with connected(speech="whisper") as link, closing(microphone(args.seconds)) as source:
            text = transcribe(link.channel, source)
        print(f"\nYou said   {text}")
    except EOFError:
        return 0
    except KeyboardInterrupt:
        return 130
    except (OSError, RuntimeError, ValueError, subprocess.TimeoutExpired, yaml.YAMLError) as error:
        parser.error(str(error))
    return 0


if __name__ == "__main__":
    sys.exit(main())
