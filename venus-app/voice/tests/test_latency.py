"""Check the timing sums, which nobody would notice being wrong."""

from struct import pack

import pytest

from benchmark.latency import STEPS, report, steps
from playback import Heard

RATE = 32000  # Bytes a second.


def sound(ms, level=0):
    return pack("<h", level) * (16 * ms)


def test_player_starts_once_the_reserve_is_full():
    h = Heard()
    h.feed(sound(100), 1.0)
    assert h.started is None
    h.feed(sound(20) + sound(100, 5000), 1.05)
    assert h.started == 1.05
    assert h.word == pytest.approx(1.17)
    h.feed(sound(500), 1.2)
    assert not h.gaps


def test_a_word_that_arrives_while_playing():
    h = Heard()
    h.feed(sound(200), 1.0)
    h.feed(sound(100, 300) + sound(100, 5000), 1.1)  # Breath, then a word.
    assert h.word == pytest.approx(1.3)


def test_running_dry_waits_for_a_full_reserve_again():
    h = Heard()
    h.feed(sound(200, 5000), 1.0)
    h.feed(sound(60, 5000), 1.5)
    assert not h.gaps
    h.feed(sound(60, 5000), 1.6)
    assert h.gaps == [pytest.approx(0.4)]


def test_a_short_answer_plays_when_it_ends():
    h = Heard()
    h.feed(sound(50, 5000), 1.0)
    h.finish(1.1)
    assert h.started == h.word == 1.1


def record(gemini=True):
    core = [("answer ready", 900), ("eve 1 first sound", 1000), ("eve 1 first word", 1250), ("eve 2 first word", 3000)]
    if gemini:
        core = [("gemini 1 asked", 10), ("gemini 1 connected (new)", 90), ("gemini 1 sent", 100), ("gemini 1 first byte", 850)] + core
    return {"voice": {"spoke": -760, "whisper": 400, "text": 420, "core": 430, "sound": 1700, "playing": 1800, "word": 1850},
            "core": [{"step": n, "ms": ms} for n, ms in core]}


@pytest.mark.parametrize("gemini", [True, False])
def test_steps_add_up_to_the_wait(gemini):
    s = steps(record(gemini))
    assert s["total"] == 2610
    assert sum(s[name] for name, _ in STEPS) == pytest.approx(s["total"])
    assert s["asked_gemini"] is gemini
    assert s["gemini"] == (750 if gemini else 0)


def test_a_clock_jump_does_not_make_impossible_steps():
    r = record()
    r["voice"] |= {"core": 1400, "answer": 1340}
    s = steps(r)
    assert s["total"] == 2610 and s["to_core"] == 40 and min(s[name] for name, _ in STEPS) >= 0


@pytest.mark.parametrize("order, backup, again", [
    (["1 asked", "1 answered"], False, False),
    (["1 asked", "2 asked", "2 answered", "1 answered"], True, False),
    (["1 asked", "1 answered", "2 asked", "2 answered"], False, True),
    (["1 asked", "2 asked", "1 answered", "3 asked", "3 answered"], True, True),
])
def test_tells_a_backup_from_a_second_round(order, backup, again):
    r = record(False)
    r["core"] = [{"step": "gemini " + n, "ms": i} for i, n in enumerate(order)] + r["core"]
    s = steps(r)
    assert (s["backup"], s["again"]) == (backup, again)


def test_report_leaves_out_questions_without_sound():
    silent = {"core": [{"step": "answer ready", "ms": 5}]}
    text = report([record(), silent])
    assert "Answered by Gemini: 1 questions" in text and "Left out 1" in text
