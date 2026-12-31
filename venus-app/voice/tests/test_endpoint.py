"""Mac and Pi endpoint checks with synthetic 10 ms frames. No mic or model."""

import json

import pytest

from core_link import BATCH, Channel
from main import WINDOW
from transcribe import NoSpeech, TurnLimit, auto_capture, transcribe, utterance
from voice_config import endpoint_settings

QUIET = bytes(WINDOW.size)
SPEECH = b"\x00\x10" * (WINDOW.size // 2)


def batches(pcm):
    for start in range(0, len(pcm), BATCH):
        yield pcm[start:start + BATCH]


@pytest.fixture
def endpoint(config, monkeypatch):
    monkeypatch.setattr("meter.webrtcvad.Vad.is_speech", lambda _, frame, rate: frame == SPEECH)
    config["speech"].update(start_ms=30, silence_timeout_ms=80)
    config["conversation"].update(pre_roll_ms=20, no_speech_timeout_ms=300, max_speech_seconds=1)
    return config


def test_short_pause_and_exact_end_inside_batch(endpoint):
    phrase = SPEECH * 6 + QUIET * 7 + SPEECH * 5
    source = batches(QUIET * 15 + phrase + QUIET * 8 + SPEECH * 10)
    result = list(utterance(source, endpoint, Channel()))
    # Keep the pre-roll and onset voting window. Stop before the next utterance.
    assert b"".join(result) == QUIET * 7 + phrase + QUIET * 8
    assert all(len(chunk) == BATCH for chunk in result[:-1])


def test_brief_noise_times_out_without_opening_turn(endpoint):
    ch = Channel()
    source = batches(SPEECH * 2 + QUIET * 28 + SPEECH * 10)
    with pytest.raises(NoSpeech):
        transcribe(ch, utterance(source, endpoint, ch), auto=True)
    assert ch.take() is None


def test_limit_discards_incomplete_turn(endpoint):
    ch = Channel()
    with pytest.raises(TurnLimit):
        transcribe(ch, utterance(batches(SPEECH * 105), endpoint, ch), auto=True)
    assert [json.loads(msg)["type"] for msg in iter(ch.take, None)] == ["wake", "cancel"]


def test_mic_closed_before_recognition(endpoint, monkeypatch):
    closed = []

    def source(seconds):
        try:
            yield from batches(SPEECH * 10 + QUIET * 20)
        finally:
            closed.append(True)

    monkeypatch.setattr("transcribe.microphone", source)
    ch = Channel()
    original = ch.send

    def send(turn, kind, **fields):
        original(turn, kind, **fields)
        if kind == "audio_end":
            assert closed
            ch.receive(json.dumps(dict(type="done", session_id=turn, transcript="OK",
                                       audio_bytes=18 * WINDOW.size)))

    monkeypatch.setattr(ch, "send", send)
    assert transcribe(ch, auto_capture(ch, endpoint), auto=True) == "OK"


def test_pause_override_ignores_wake_settings(config, write_config):
    config["wake"] = {"model": "future"}
    path = write_config()
    original = path.read_bytes()
    assert endpoint_settings(path, silence_ms=900)["speech"]["silence_timeout_ms"] == 900
    with pytest.raises(ValueError):
        endpoint_settings(path, silence_ms=0)
    assert path.read_bytes() == original


def test_pi_stops_early_and_closes_before_whisper(endpoint, monkeypatch):
    import auto

    closed = []
    phrase = SPEECH * 6 + QUIET * 7 + SPEECH * 5

    def stream(*args, **kwargs):
        try:
            for offset in range(0, len(phrase), WINDOW.size):
                yield phrase[offset:offset + WINDOW.size]
            yield from [QUIET] * 8
            pytest.fail("read beyond the end pause")
        finally:
            closed.append(True)

    def recognize(worker, pcm, mode, threads):
        assert closed and pcm == phrase + QUIET * 8
        return "hello", 10, 0, 0

    choices = iter(["", "q"])
    monkeypatch.setattr("builtins.input", lambda _: next(choices))
    monkeypatch.setattr(auto, "capture", stream)
    monkeypatch.setattr(auto, "recognize", recognize)
    auto.session(None, endpoint, "medium", 4)
    assert closed


def test_pi_quiet_and_clipped_turns_never_reach_whisper(endpoint, monkeypatch):
    import auto

    turns = iter([QUIET, SPEECH])
    choices = iter(["", "", "q"])

    def stream(*args, **kwargs):
        yield from [next(turns)] * 110

    monkeypatch.setattr("builtins.input", lambda _: next(choices))
    monkeypatch.setattr(auto, "capture", stream)
    monkeypatch.setattr(auto, "recognize", lambda *_: pytest.fail("incomplete speech"))
    auto.session(None, endpoint, "medium", 4)
