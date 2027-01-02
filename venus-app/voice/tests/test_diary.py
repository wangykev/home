"""A test report has the sound of both sides, every message, and nothing between requests."""

from array import array
import json
import wave

import pytest

import diary
from benchmark.handsfree import HandsFree
from core_link import Channel
from tests.test_session import LOUD, QUIET, FakeSound


@pytest.fixture
def book(tmp_path):
    d = diary.Diary(tmp_path)
    yield d
    d.close()


def events(d):
    d.close()
    return [json.loads(line) for line in (d.folder / "events.jsonl").read_text(encoding="utf-8").splitlines()]


def sides(d, name="001.wav"):
    with wave.open(str(d.folder / "sound" / name)) as clip:
        assert (clip.getnchannels(), clip.getframerate()) == (2, 16000)
        both = array("h", clip.readframes(clip.getnframes()))
    return both[0::2], both[1::2]


def test_saves_each_request_and_the_moments_around_it(book):
    for _ in range(500):
        book.frame(QUIET, "IDLE")
    for _ in range(100):
        book.frame(LOUD, "CAPTURING")
    for _ in range(1000):
        book.frame(QUIET, "IDLE")
    book.frame(LOUD, "LISTENING")
    assert [e["file"] for e in events(book) if e["what"] == "sound"] == ["001.wav", "002.wav"]
    heard, played = sides(book)
    assert len(heard) == 160 * (300 + 100 + 799) and not any(played)
    assert not any(heard[:160 * 300]) and all(heard[160 * 300:160 * 400])


def test_what_she_plays_is_beside_what_she_hears_and_a_cut_is_noted(book):
    sound = book.player(FakeSound)()
    sound.feed(LOUD * 50)
    for _ in range(30):
        book.frame(QUIET, "SPEAKING")
    sound.stop()
    for _ in range(10):
        book.frame(QUIET, "SPEAKING")
    assert sound.stopped and sound.pcm == LOUD * 50
    assert "cut_off" in [e["what"] for e in events(book)]
    _, played = sides(book)
    assert [any(played[160 * i:160 * i + 160]) for i in range(40)] == [False] * 12 + [True] * 18 + [False] * 10


def test_an_answer_that_ends_by_itself_is_not_a_cut(book):
    sound = book.player(FakeSound)()
    sound.feed(LOUD)
    sound.over = True
    sound.stop()
    assert "cut_off" not in [e["what"] for e in events(book)]


def test_messages_both_ways_and_near_misses(book):
    channel = Channel()
    hands = HandsFree(lambda pcm: None, channel)
    hands.save(book)
    channel.send("a" * 32, "ask", text="Is it “cold”?")
    channel.take()
    channel.send("a" * 32, bytes(1025))
    channel.take()
    channel.receive(json.dumps({"type": "ignored", "text": "did you see it", "why": "not for her"}))
    for score in (.1, .6, .8, .2, .1):
        book.frame(QUIET, "IDLE", score)
    found = events(book)
    assert [e["message"]["type"] for e in found if "message" in e] == ["ask", "ignored"]
    assert [e["peak"] for e in found if e["what"] == "wake_score"] == [.8]


def test_describing_a_computer_without_a_respeaker(capsys):
    diary.about()
    assert "ReSpeaker couldn't be read" in capsys.readouterr().out
