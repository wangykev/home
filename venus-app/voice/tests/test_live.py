"""Core hears a request as it is spoken, and Whisper takes over when it can't."""

from concurrent.futures import Future
import json
import sys
from time import monotonic, sleep
from types import SimpleNamespace

import pytest

import live
from benchmark.handsfree import HandsFree
from core_link import Channel
from tests.test_pause import Ear
from tests.test_session import LOUD, QUIET, feed, make_session, speak  # noqa: F401


def sent(channel, until=lambda items: True):
    """What left for Core. Sound goes through another thread, so wait for it."""
    items, end = [], monotonic() + 3
    while True:
        while (data := channel.take()) is not None:
            items.append(data if isinstance(data, bytes) else json.loads(data))
        if until(items) or monotonic() > end:
            return items
        sleep(.005)


def play(home, frames, frame=QUIET):
    """Feed it while a connection takes what is sent, as in real use."""
    out = []
    for _ in range(0, frames, 50):
        feed(home.s, min(50, frames), frame)
        frames -= 50
        while not home.hands.live.queue.empty():
            sleep(.001)
        out += sent(home.channel)
    return out


@pytest.fixture
def home(make_session, config):  # noqa: F811
    config["speech"]["silence_timeout_ms"] = 700
    s, channel, ear = make_session(max_speech_seconds=20), Channel(), Ear()
    channel.listens = True
    decodes = []
    hands = HandsFree(lambda pcm: decodes.append(pcm) or Future(), channel)
    hands.live = live.Live(lambda: hands.chat, ear, hands.said)
    s.on_audio, s.guess, s.judge, s.live = hands.submit, hands.guess, ear, hands.live
    feed(s, wake=True)
    speak(s)
    yield SimpleNamespace(s=s, channel=channel, ear=ear, hands=hands, decodes=decodes)
    hands.live.close()


def listened(home, text="Turn on the light.", **more):
    home.channel.receive(json.dumps({"type": "listened", "session_id": home.s.turn, "text": text, "ago": 480, **more}))


def test_core_ends_the_request_and_whisper_never_runs(home):
    items = play(home, 50, LOUD)
    items += play(home, 200)  # Long past the timer.
    assert home.s.state == "CAPTURING" and not home.decodes and not home.ear.asked
    whole = len(home.s.pcm) // live.FRAME
    items += sent(home.channel, lambda i: len(items) + len(i) > whole)
    assert len(items) == 1 + whole
    assert items[0] == {"type": "listen", "session_id": home.s.turn}
    assert all(len(i) == live.FRAME + 1 and i[-1] == live.UNKNOWN for i in items[1:])
    assert b"".join(i[:-1] for i in items[1:]) == bytes(home.s.pcm)[:whole * live.FRAME]
    turn = home.s.turn
    listened(home)
    home.hands.step(home.s, QUIET)
    assert home.s.state == "THINKING" and home.s.paused == 480
    home.hands.step(home.s, QUIET)
    [ask] = sent(home.channel)
    assert ask["type"] == "ask" and ask["session_id"] == turn and ask["text"] == "Turn on the light."
    assert home.hands.times["live"] == 1 and not home.decodes


@pytest.mark.parametrize("quiet", [10, 100])
def test_whisper_takes_over_when_core_cannot_listen(home, quiet):
    feed(home.s, 50, LOUD)
    feed(home.s, quiet)
    listened(home, "", reason="unavailable")
    feed(home.s, max(2, 71 - quiet))
    assert home.s.state == "THINKING" and len(home.decodes) == 1
    assert len(home.decodes[0]) >= 56 * len(LOUD)  # All of it, from the start.


def test_whisper_takes_over_when_core_says_nothing(home):
    play(home, 599)
    assert home.s.state == "CAPTURING" and not home.decodes
    feed(home.s, 3)
    assert home.s.state == "THINKING" and len(home.decodes) == 1
    assert {"type": "listen_end", "session_id": home.s.turn} in sent(home.channel)


def test_a_noise_goes_back_to_waiting(home):
    listened(home, "")
    feed(home.s)
    assert home.s.state == "IDLE" and not home.decodes


def test_cancel_stops_the_sound(home):
    feed(home.s, 20, LOUD)
    turn = home.s.turn
    home.s.gap()
    assert sent(home.channel, lambda i: {"type": "listen_end", "session_id": turn} in i)[-1]["type"] == "listen_end"
    sleep(.02)
    assert sent(home.channel) == []


def test_core_asks_how_finished_it_sounds(home):
    judge = json.dumps({"type": "judge", "session_id": home.s.turn})
    home.channel.receive(judge)
    feed(home.s, 20)
    home.ear.asked[0].set_result(0.9)
    feed(home.s)
    home.channel.receive(judge)
    feed(home.s)
    home.ear.asked[1].set_exception(RuntimeError())
    feed(home.s)
    scores = [i["score"] for i in sent(home.channel) if isinstance(i, dict) and i["type"] == "sound"]
    assert scores == [0.9, -1]


def test_a_core_that_cannot_listen_is_never_sent_sound(home):
    home.s.cancel("test")
    sent(home.channel)
    home.channel.listens = False
    feed(home.s, wake=True)
    speak(home.s)
    feed(home.s, 70)
    assert home.s.state == "THINKING" and len(home.decodes) == 1
    assert all(i["type"] != "listen" for i in sent(home.channel))


FAKE = """
import sys
print("ready", flush=True)
while len(head := sys.stdin.buffer.read(4)) == 4:
    if sys.stdin.buffer.read(1024)[0] == 9: sys.exit()
    print(head[0] / 10, flush=True)
"""


def test_silero_answers_and_survives_its_process_ending(capfd):
    s = live.Silero([sys.executable, "-c", FAKE])
    try:
        end = monotonic() + 10
        while (chance := s.chance(7, bytes(1024))) == live.UNKNOWN and monotonic() < end:
            sleep(.01)
        assert chance == 70
        assert s.chance(7, b"\x09" + bytes(1023)) == live.UNKNOWN
        assert s.chance(7, bytes(1024)) == live.UNKNOWN
        assert capfd.readouterr().out.count("Silero stopped") == 1
    finally:
        s.close()
