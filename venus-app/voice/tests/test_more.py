"""Adding to a request, a line before a slow answer, and reminders nobody asked for."""

from concurrent.futures import Future
import json
from time import sleep
from types import SimpleNamespace

import pytest

import core_link
import live
from benchmark import handsfree
from benchmark.handsfree import HandsFree
from core_link import Channel
from main import SAMPLES
from tests.test_live import sent
from tests.test_pause import Ear
from tests.test_session import LOUD, QUIET, FakeSound, feed, make_session, speak  # noqa: F401

FAINT = (200).to_bytes(2, "little") * SAMPLES  # Venus in the microphone, or a TV.
WORD = b"\x00\x20" * 8000  # Half a second.


@pytest.fixture
def home(make_session, config, monkeypatch):  # noqa: F811
    """A request that Core has just heard, on a clock that only moves with the sound."""
    clock = SimpleNamespace(now=1000.0)
    for module in (handsfree, live, core_link):
        monkeypatch.setattr(module, "monotonic", lambda: clock.now)
    config["speech"]["silence_timeout_ms"] = 700
    s, channel, sounds = make_session(follow_up_seconds=0), Channel(), []
    channel.listens = True

    def play():
        sounds.append(FakeSound())
        return sounds[-1]

    hands = HandsFree(lambda pcm: Future(), channel, play, bell=play)
    hands.live = live.Live(lambda: hands.chat, Ear(), hands.said)
    s.on_audio, s.guess, s.live = hands.submit, hands.guess, hands.live
    h = SimpleNamespace(s=s, hands=hands, channel=channel, sounds=sounds, clock=clock, out=[])

    def run(seconds, frame=QUIET):
        for _ in range(round(seconds * 100)):
            clock.now += .01
            hands.feed(s, frame)
            if hands.live.queue.qsize() or channel.pending:
                collect()

    def collect():
        while hands.live.queue.qsize():
            sleep(0)
        h.out += sent(channel)

    def core(kind, turn=None, **fields):
        channel.receive(json.dumps({"type": kind, "session_id": turn or s.turn, **fields}))

    def done(answer="Blue light scatters.", **more):
        core("done", answer=answer, speech=True, **more)
        channel.receive(WORD)
        core("tts_end")

    h.run, h.core, h.done = run, core, done
    h.asks = lambda: [m for m in h.out if isinstance(m, dict) and m["type"] == "ask"]
    feed(s, wake=True)
    speak(s)
    run(.5, LOUD)
    h.first = s.turn
    core("listened", text="Turn on the light.", ago=500, sound=.9)
    run(.02)
    assert s.state == "THINKING" and [a["text"] for a in h.asks()] == ["Turn on the light."]
    h.out.clear()
    yield h
    hands.live.close()


def loud(h):
    """The sound that wasn't silenced on its way to Core."""
    return sum(isinstance(m, bytes) and any(m[:live.FRAME]) for m in h.out)


def ended(h):
    return {"type": "listen_end", "session_id": h.first} in h.out


def test_listens_for_three_seconds_and_then_no_more(home):
    home.run(2.3)
    assert not ended(home)
    home.run(.4)
    assert ended(home) and not home.hands.live.adding
    home.out.clear()
    home.run(1, LOUD)  # A conversation during a slow answer.
    assert home.out == [] and home.s.state == "THINKING"


@pytest.mark.parametrize("score, seconds", [(.9, 3), (-1, 3), (.05, 6), (None, 3)])
def test_how_long_depends_on_the_sound(home, score, seconds):
    home.hands.live._go_on(bytearray(), {"text": "x", "ago": 500, "sound": score})
    assert home.hands.live.until == pytest.approx(home.clock.now + seconds - .5)


def test_venus_and_the_room_never_reach_core_while_she_talks(home):
    home.done()
    home.run(.3, FAINT)
    assert home.s.state == "SPEAKING"
    home.out.clear()
    home.run(.3, FAINT)
    assert home.out and loud(home) == 0


def test_their_own_voice_does_reach_core_while_she_talks(home):
    home.done()
    home.run(.2, FAINT)
    home.out.clear()
    home.run(.9, LOUD)
    assert loud(home) > 10


def test_joined_request_replaces_the_answer(home):
    home.done()
    home.run(.1)
    [sound] = home.sounds
    home.core("more", what="join", text="Turn on the light and the TV.", first="Turn on the light.")
    home.run(.02)
    assert sound.stopped and home.s.state == "THINKING" and home.s.turn != home.first
    [ask] = home.asks()
    assert ask == {"type": "ask", "session_id": home.s.turn, "reason": "follow_up",
                   "text": "Turn on the light and the TV.", "first": "Turn on the light."}
    home.done("Both are on.")  # The rest of the first answer is never heard.
    home.run(.05)
    assert home.sounds[1].pcm == WORD


def test_also_waits_for_the_answer_to_finish(home):
    home.done()
    home.run(.1)
    home.core("more", what="also", text="and the TV")
    home.run(.3)
    assert home.s.state == "SPEAKING" and not home.sounds[0].stopped and not home.asks()
    home.sounds[0].over = True
    home.run(.03)
    [ask] = home.asks()
    assert ask["also"] is True and "first" not in ask and ask["text"] == "and the TV"
    assert home.s.state == "THINKING"
    assert not any(isinstance(m, dict) and m["type"] == "reset" for m in home.out)


def test_also_works_just_after_the_answer(home):
    home.done()
    home.run(.1)
    home.sounds[0].over = True
    home.run(.1)
    assert home.s.state == "IDLE" and home.hands.live.adding
    home.core("more", turn=home.first, what="also", text="and the TV")
    home.run(.02)
    assert home.asks()[0]["also"] is True and home.s.state == "THINKING"


def test_a_new_wake_drops_what_they_were_adding(home):
    home.done()
    home.run(.1)
    home.sounds[0].over = True
    home.run(.1)
    home.s.detector.feed.side_effect = lambda _, armed: armed
    home.run(.01)
    assert home.s.state in ("LISTENING", "CAPTURING")
    home.s.detector.feed.side_effect = lambda _, armed: False
    home.core("more", turn=home.first, what="also", text="and the TV")
    home.run(.1)
    assert not home.asks() and not home.hands.live.adding


def test_an_answer_waits_while_they_go_on_but_not_for_long(home):
    home.core("going", on=True)
    home.run(.1, LOUD)
    home.done()
    home.run(.5, LOUD)
    assert not home.sounds
    home.run(4, LOUD)  # Somebody else, who won't stop.
    assert home.sounds and home.sounds[0].pcm == WORD


def test_noise_hardly_delays_an_answer(home):
    home.run(.1, LOUD)
    home.done()
    home.run(.7, LOUD)
    assert home.sounds


def test_line_before_a_slow_answer_uses_the_same_speaker(home):
    home.core("wait", answer="Let me look that up.")
    home.channel.receive(WORD)
    home.core("tts_end")
    home.run(.05)
    assert home.s.state == "THINKING" and home.sounds[0].pcm == WORD and not home.sounds[0].finished
    home.run(2)
    home.done("It is 20 degrees.")
    home.run(.05)
    assert home.s.state == "SPEAKING" and len(home.sounds) == 1
    assert home.sounds[0].pcm == WORD * 2 and home.sounds[0].finished
    home.sounds[0].over = True
    home.run(.02)
    assert home.s.state == "IDLE"


def test_line_finishes_when_the_answer_is_not_spoken(home):
    home.core("wait", answer="Let me look that up.")
    home.channel.receive(WORD)
    home.core("tts_end")
    home.run(.05)
    home.core("done", answer="On the board.")
    home.run(.05)
    assert home.s.state == "SPEAKING" and home.sounds[0].finished and not home.sounds[0].stopped


def notice(h, text="Call the dentist."):
    h.channel.receive(json.dumps({"type": "notice", "session_id": "f" * 32, "answer": text}))
    h.channel.receive(WORD)
    h.channel.receive(json.dumps({"type": "tts_end", "session_id": "f" * 32}))


def test_button_starts_a_request_only_when_idle(home):
    press = json.dumps({"type": "wake"})
    home.channel.receive(press)  # She is still thinking.
    home.run(.05)
    assert home.s.state == "THINKING"
    idle(home)
    home.run(.5)
    assert home.s.state == "IDLE"  # The early press doesn't count later.
    home.channel.receive(press)
    home.run(.05)
    assert home.s.state == "LISTENING"


def idle(h):
    h.done()
    h.run(.1)
    h.sounds[0].over = True
    h.run(3)
    assert h.s.state == "IDLE"
    h.sounds.clear()


def test_reminder_waits_for_the_answer(home):
    notice(home)
    home.run(.1)
    assert not home.sounds
    idle(home)


def test_reminder_is_said_when_idle_and_stops_for_a_wake(home):
    idle(home)
    notice(home)
    home.run(.05)
    [sound] = home.sounds
    assert sound.pcm == WORD and sound.finished and home.s.state == "IDLE"
    home.s.detector.feed.side_effect = lambda _, armed: armed
    home.run(.02)
    assert sound.stopped and home.hands.notice is None


def test_reminder_comes_after_the_chime(home):
    idle(home)
    home.channel.receive(json.dumps({"type": "ringing", "on": True}))
    notice(home)
    home.run(.1)
    [chime] = home.sounds
    assert chime.pcm == b""
    chime.over = True
    home.run(.1)
    assert home.sounds[1].pcm == WORD
    home.run(5)
    assert len(home.sounds) == 2  # No chime over the words.
    home.sounds[1].over = True
    home.run(.1)
    assert len(home.sounds) == 3


def test_old_reminders_are_dropped_and_a_lost_core_ends_one(home):
    idle(home)
    notice(home)
    home.clock.now += 61
    home.run(.05)
    assert not home.sounds
    home.channel.receive(json.dumps({"type": "notice", "session_id": "f" * 32, "answer": "Hi."}))
    home.run(.05)
    assert home.sounds and not home.sounds[0].finished
    home.channel.drop()
    home.hands.remind(home.s)
    assert home.sounds[0].finished
