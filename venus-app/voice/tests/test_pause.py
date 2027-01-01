"""Smart Turn decides how long a pause lasts, and Whisper starts early on a guess."""

from concurrent.futures import Future
import sys
from types import SimpleNamespace

import pytest

import pause
from benchmark.handsfree import HandsFree
from tests.test_session import LOUD, QUIET, feed, make_session, speak  # noqa: F401


class Ear:
    def __init__(self):
        self.asked = []

    def ask(self, pcm):
        self.asked.append(Future())
        return self.asked[-1]


@pytest.fixture
def heard(make_session, config):  # noqa: F811
    config["speech"]["silence_timeout_ms"] = 700
    s, ear, guesses = make_session(), Ear(), []
    s.judge, s.guess = ear, guesses.append
    feed(s, wake=True)
    speak(s)
    return SimpleNamespace(s=s, ear=ear, guesses=guesses)


@pytest.mark.parametrize("score, ends", [(0.9, 400), (0.2, 1500), (None, 700), ("broken", 700)])
def test_the_verdict_sets_the_pause(heard, score, ends):
    feed(heard.s, 20)
    [verdict] = heard.ear.asked
    if score == "broken":
        verdict.set_exception(RuntimeError())
    elif score is not None:
        verdict.set_result(score)
    feed(heard.s, ends // 10 - 21)
    assert heard.s.state == "CAPTURING"
    feed(heard.s)
    assert heard.s.state == "THINKING" and heard.s.paused == ends
    assert len(heard.guesses) == (score == 0.9)


def test_a_late_verdict_ends_it_at_once(heard):
    feed(heard.s, 55)
    heard.ear.asked[0].set_result(0.9)
    feed(heard.s, 2)
    assert heard.s.state == "THINKING" and heard.s.paused == 570


def test_going_on_drops_the_guess_and_asks_again(heard):
    feed(heard.s, 20)
    heard.ear.asked[0].set_result(0.9)
    feed(heard.s, 5)
    feed(heard.s, 1, LOUD)
    assert [g is None for g in heard.guesses] == [False, True]
    feed(heard.s, 69)  # The usual timer is back.
    assert heard.s.state == "CAPTURING" and len(heard.ear.asked) == 2
    feed(heard.s)
    assert heard.s.state == "THINKING"


def test_an_old_verdict_cannot_end_a_new_pause(heard):
    feed(heard.s, 20)
    feed(heard.s, 1, LOUD)
    heard.ear.asked[0].set_result(0.9)
    feed(heard.s, 60)
    assert heard.s.state == "CAPTURING" and not heard.guesses


def test_cancel_drops_the_guess(heard):
    feed(heard.s, 20)
    heard.ear.asked[0].set_result(0.9)
    feed(heard.s)
    heard.s.gap()
    assert heard.guesses[-1] is None


def test_whisper_keeps_a_right_guess_and_drops_a_wrong_one():
    decodes = []

    def decode(pcm):
        decodes.append((pcm, Future()))
        return decodes[-1][1]

    w = HandsFree(decode)
    w.guess(b"a")
    w.submit("1", b"ab")
    assert w.pending is decodes[0][1] and len(decodes) == 1
    w.pending = None
    w.guess(b"c")
    w.guess(None)
    w.guess(b"d")  # Whisper is still busy with the wrong one, so this waits for the end.
    w.submit("2", b"cd")
    assert [pcm for pcm, _ in decodes] == [b"a", b"c", b"cd"] and w.pending is decodes[2][1]


def test_a_guess_from_before_is_never_used_again():
    w = HandsFree(lambda pcm: Future())
    w.guess(b"a")
    w.early.set_result(("wrong", 1, 0, 0))
    w.guess(None)
    w.submit("1", b"b")
    assert not w.pending.done()


FAKE = """
import struct, sys
print("ready", flush=True)
while head := sys.stdin.buffer.read(4):
    n, = struct.unpack("<I", head)
    if n == 2: sys.exit()
    sys.stdin.buffer.read(n)
    print(n / 1000, flush=True)
"""


def test_judge_answers_and_survives_its_process_ending(capsys):
    j = pause.Judge([sys.executable, "-c", FAKE])
    try:
        assert j.last.result(10) == b"ready\n"
        assert j.ask(bytes(500)).result(10) == 0.5
        with pytest.raises(RuntimeError):
            j.ask(bytes(2)).result(10)
        assert j.ask(bytes(500)) is None
        assert capsys.readouterr().out.count("Smart Turn stopped") == 1
    finally:
        j.close()


def test_judge_takes_one_question_at_a_time():
    j = pause.Judge([sys.executable, "-c", "import time; time.sleep(30)"])
    assert j.ask(bytes(500)) is None  # Still loading.
    j.close()


def test_missing_smart_turn_leaves_the_timer(monkeypatch, tmp_path):
    monkeypatch.setattr(pause, "HERE", tmp_path / "voice")
    assert pause.judge() is None


@pytest.mark.parametrize("text, ends, words_at", [
    ("Turn on the light.", 400, 30), ("Turn on the light.", 570, 55), ("Turn on the", 1500, 30), (None, 400, 30)])
def test_the_words_can_ask_for_more_time(heard, text, ends, words_at):
    draft = Future()
    heard.s.guess = lambda pcm: pcm and draft
    feed(heard.s, 20)
    heard.ear.asked[0].set_result(0.9)
    feed(heard.s, words_at - 20)
    draft.set_result((text, 1, 0, 0)) if text else draft.set_exception(RuntimeError())
    feed(heard.s, ends // 10 - words_at - 1)
    assert heard.s.state == "CAPTURING"
    feed(heard.s)
    assert heard.s.state == "THINKING" and heard.s.paused == ends


def test_going_on_while_whisper_reads_keeps_one_request(heard):
    heard.s.guess = lambda pcm: pcm and Future()
    feed(heard.s, 20)
    heard.ear.asked[0].set_result(0.9)
    feed(heard.s, 60)
    feed(heard.s, 1, LOUD)
    assert heard.s.state == "CAPTURING" and heard.s.draft is None


@pytest.mark.parametrize("text", ["Turn on the", "Set a timer for", "Add milk and", "How many ounces are", "Why is",
                                  "Remind me to-", "Play", "", "What's", "Set a timer.", "How long should I", "Can you?"])
def test_words_that_need_more(text):
    assert pause.goes_on(text)


@pytest.mark.parametrize("text", ["Turn the lights on.", "Turn it on", "Stop.", "What time is it?", "Is the heating on?",
                                  "Why is the sky blue?", "Yes", "Turn on the bedroom light.", "Play some jazz"])
def test_whole_requests(text):
    assert not pause.goes_on(text)
