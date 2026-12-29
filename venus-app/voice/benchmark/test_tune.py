"""Exercise the worker protocol in memory, without Whisper or ALSA."""

import io
from types import SimpleNamespace

import pytest

from benchmark import tune


def test_two_turns_and_long_audio_fallback():
    worker = SimpleNamespace(stdin=io.BytesIO(), stdout=io.BytesIO(b"10\t42\tone\n20\t53\ttwo\n"))
    for text, seconds in (("one", 1), ("two", 9)):
        pcm = bytes(seconds * tune.RATE)
        assert tune.recognize(worker, pcm, "short", 2)[0] == text
        header, data = worker.stdin.getvalue().split(b"\n", 1)
        samples, threads, window, _ = map(int, header.split())
        assert data == pcm and samples * 2 == len(data) and threads == 2
        assert (window == 0) == (seconds == 9)
        worker.stdin = io.BytesIO()


def test_worker_eof_never_returns_a_partial_result():
    worker = SimpleNamespace(stdin=io.BytesIO(), stdout=io.BytesIO(b"10\t42\tunfinished"))
    with pytest.raises(RuntimeError):
        tune.recognize(worker, bytes(320), "reference", 4)


def test_speed_only_breaks_accuracy_ties():
    slow = tune.Trial("medium", 2, 0, 400)
    fast = tune.Trial("medium", 3, 0, 300)
    wrong = tune.Trial("short", 4, 1, 200)
    assert tune.best([slow, fast, wrong]) == fast


def test_bad_padded_turn_disqualifies_faster_mode(monkeypatch, capsys):
    def decode(worker, pcm, mode, threads):
        padded = len(pcm) == 4 * tune.RATE
        wrong = padded and mode == "short"
        return "repeat repeat" if wrong else "hello", 100 if mode == "short" else 200, 10, 42

    monkeypatch.setattr(tune, "recognize", decode)
    tune.sweep(None, [("hello", bytes(tune.RATE))])
    assert "--mode short" not in capsys.readouterr().out
