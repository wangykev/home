"""Smart Turn decides how long a pause lasts, and Whisper starts early on a guess."""

from concurrent.futures import Future
import json
import sys
from types import SimpleNamespace

import pytest

import pause
from benchmark.handsfree import HandsFree
from core_link import Channel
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
    s, ear, guesses = make_session(max_speech_seconds=20), Ear(), []
    s.judge, s.guess = ear, guesses.append  # Returns None, as when Whisper is busy.
    feed(s, wake=True)
    speak(s)
    return SimpleNamespace(s=s, ear=ear, guesses=guesses)


@pytest.mark.parametrize("score, ends", [(0.9, 2000), (0.2, 2000), (0.05, 3000), (None, 700), ("broken", 700)])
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
    assert bool(heard.guesses) == (type(score) is float)


def test_a_late_verdict_ends_it_at_once(heard):
    heard.s.guess = None  # No Whisper.
    feed(heard.s, 55)
    heard.ear.asked[0].set_result(0.9)
    feed(heard.s, 2)
    assert heard.s.state == "THINKING" and heard.s.paused == 570


def test_going_on_drops_the_guess_and_asks_again(heard):
    heard.s.guess = lambda pcm: heard.guesses.append(pcm) or Future()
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
    heard.s.guess = lambda pcm: heard.guesses.append(pcm) or Future()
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


class Words(Future):
    """What HandsFree.guess returns."""


@pytest.mark.parametrize("score, words, ends, words_at", [
    (0.9, (0, 0), 400, 30), (0.9, (0, 0), 570, 55), (0.9, (2000, 0), 2000, 30), (0.9, None, 2000, 30),
    (0.3, (0, 800), 800, 30), (0.05, (0, 800), 800, 30), (0.3, (0, 1200), 1200, 30), (0.05, (0, 1200), 3000, 30),
    (0.3, (0, 0), 2000, 30), (0.05, (3000, 0), 3000, 30), (0.3, (0, 800), 970, 95)])
def test_sound_and_words_settle_the_pause_together(heard, score, words, ends, words_at):
    draft = Words()
    heard.s.guess = lambda pcm: pcm and draft
    feed(heard.s, 20)
    heard.ear.asked[0].set_result(score)
    feed(heard.s, words_at - 20)
    if words:
        draft.set_result(words)
    feed(heard.s, ends // 10 - words_at - 1)
    assert heard.s.state == "CAPTURING"
    feed(heard.s)
    assert heard.s.state == "THINKING" and heard.s.paused == ends


def test_going_on_while_whisper_reads_keeps_one_request(heard):
    heard.s.guess = lambda pcm: pcm and Words()
    feed(heard.s, 20)
    heard.ear.asked[0].set_result(0.9)
    feed(heard.s, 60)
    feed(heard.s, 1, LOUD)
    assert heard.s.state == "CAPTURING" and heard.s.draft is None and heard.s.score is None


def test_core_judges_the_words():
    chat = Channel()
    w = HandsFree(lambda pcm: Future(), chat)
    draft = w.guess(b"a")
    assert not draft.done() and chat.take() is None
    w.early.set_result(("Set a timer for", 1, 0, 0))
    assert not draft.done()
    asked = json.loads(chat.take())
    assert (asked["type"], asked["text"]) == ("words", "Set a timer for")
    chat.receive(json.dumps({"type": "words", "session_id": "0" * 32, "wait": 1, "ends": 1}))
    assert not draft.done()  # About an earlier pause.
    chat.receive(json.dumps({"type": "words", "session_id": asked["session_id"], "wait": 2000, "ends": 0}))
    assert draft.done() and draft.result() == (2000, 0)


@pytest.mark.parametrize("answer", ["", RuntimeError(), None])
def test_no_answer_about_the_words_settles_nothing(monkeypatch, answer):
    clock = [0.0]
    monkeypatch.setattr("benchmark.handsfree.monotonic", lambda: clock[0])
    w = HandsFree(lambda pcm: Future(), Channel())
    draft = w.guess(b"a")
    if isinstance(answer, Exception):
        w.early.set_exception(answer)
    else:
        w.early.set_result(("" if answer == "" else "Hello there", 1, 0, 0))
    if answer is None:
        assert not draft.done()  # Sent. Core stays silent.
        clock[0] = 0.4
    assert draft.done() and draft.result() == (0, 0)
