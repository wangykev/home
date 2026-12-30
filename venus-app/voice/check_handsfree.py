"""Replay a synthetic wake, command and follow-up. Never open the mic or LEDs."""

from contextlib import closing
import sys
from time import sleep

from benchmark.handsfree import local_whisper
from benchmark.score import RATE, read_clips
from main import WINDOW, WINDOW_MS
from session import Conversation
from voice_config import default_config, settings
from wake import Detector, load_model


def check(config, detector, whisper, clips):
    def notify(state, reason):
        print(f"  {state:10} {reason}", flush=True)

    config["conversation"]["follow_up_seconds"] = 8  # Off by default. Exercise it here.
    session = Conversation(config, detector, whisper.submit, notify)

    def play(pcm):
        # Duplicate each sample into both channels of the normal ALSA buffer.
        stereo = bytearray(len(pcm) * 2)
        stereo[0::4] = stereo[2::4] = pcm[::2]
        stereo[1::4] = stereo[3::4] = pcm[1::2]
        for frame in session.buffer.feed(stereo):
            whisper.feed(session, frame)

    (_, keyword), (_, first), (_, second) = clips
    play(bytes(RATE) + first + bytes(RATE))
    if session.state != "IDLE" or session.completed:
        raise RuntimeError("Unprompted speech opened a turn")
    if whisper.chat:
        # A person may wait before waking Venus. Exercise the real idle socket.
        print("  Waiting 4s before the wake to check the idle connection…", flush=True)
        sleep(4)
    play(keyword + bytes(RATE // 2))
    if session.state != "LISTENING":
        raise RuntimeError("Synthetic Hey Venus did not open a speech window")
    for pcm in (first, second):
        play(pcm + bytes(2 * RATE))
        while session.state == "THINKING":
            sleep(WINDOW_MS / 1000)
            play(bytes(WINDOW.size))
        if session.state != "FOLLOW_UP":
            raise RuntimeError("Expected a transcript and a fresh follow-up window")
    play(bytes(RATE * config["conversation"]["follow_up_seconds"]))
    if (session.state, detector.wakes, whisper.transcripts, session.follow_ups) != ("IDLE", 1, 2, 1):
        raise RuntimeError("Unexpected final state or turn counts")
    print("PASS | 1 wake · 2 transcripts · 1 follow-up · back to idle · mic off")


if __name__ == "__main__":
    path = default_config()
    config = settings(path)
    wake = config["wake"]
    clips = read_clips()
    chat = sys.argv[1:] == ["--chat"]
    with (closing(load_model(path.parent / wake["model"], wake["sha256"])) as model,
          local_whisper(chat=chat) as whisper):
        check(config, Detector(model, wake["threshold"], wake["cooldown_ms"]), whisper, clips)
