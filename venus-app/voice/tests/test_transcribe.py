"""No mic, model files, or user settings."""

import json
import sys

import pytest

from core_link import BATCH, Channel
import transcribe


def test_no_implicit_mic(monkeypatch):
    monkeypatch.setattr(transcribe, "microphone", lambda *_: pytest.fail("opened mic"))
    for args in ([], ["--seconds", "0"], ["--seconds", "16"]):
        monkeypatch.setattr(sys, "argv", ["transcribe.py", *args])
        with pytest.raises(SystemExit):
            transcribe.main()


def test_silence_cancels_without_recognition():
    ch = Channel()
    with pytest.raises(RuntimeError, match="No speech"):
        transcribe.transcribe(ch, [bytes(BATCH)])
    assert [json.loads(msg)["type"] for msg in iter(ch.take, None)] == ["wake", "cancel"]


def test_one_manual_turn(monkeypatch):
    ch = Channel()
    monkeypatch.setattr(transcribe.webrtcvad.Vad, "is_speech", lambda *_: True)
    data = bytes(BATCH)

    def result(turn):
        wake, start = json.loads(ch.take()), json.loads(ch.take())
        assert wake["reason"] == start["reason"] == "manual"
        assert wake["session_id"] == start["session_id"] == turn
        assert ch.take() == data
        assert json.loads(ch.take())["type"] == "audio_end"
        return dict(type="done", session_id=turn, audio_bytes=len(data), transcript="Hello")

    monkeypatch.setattr(ch, "result", result)
    assert transcribe.transcribe(ch, [data]) == "Hello"


def test_auto_prompt_keeps_mic_off_until_enter(monkeypatch, config):
    monkeypatch.setattr("builtins.input", lambda _: "q")
    monkeypatch.setattr(transcribe, "microphone", lambda *_: pytest.fail("opened mic"))
    transcribe.auto_session(config)
