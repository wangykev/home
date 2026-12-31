"""Offline scoring and audio format checks. No model, device or YAML needed."""

import io
import wave

from benchmark import score


def test_formatting_and_word_edits():
    assert score.words("50% in 7 minutes!") == score.words("fifty per cent in seven minutes")
    assert score.edits(["turn", "on"], ["turn", "off"]) == 1
    assert score.edits(["open"], ["please", "open"]) == 1
    assert score.edits(["turn", "on"], []) == 2


def test_whisper_receives_mono_wav_on_stdin(monkeypatch):
    pcm = bytes(range(64))

    def recognize(cmd, *, input, **kwargs):
        with wave.open(io.BytesIO(input)) as wav:
            assert (wav.getframerate(), wav.getnchannels(), wav.getsampwidth()) == (16000, 1, 2)
            assert wav.readframes(wav.getnframes()) == pcm
        return b"hello"

    monkeypatch.setattr(score.subprocess, "check_output", recognize)
    assert score.whisper(pcm) == "hello"
