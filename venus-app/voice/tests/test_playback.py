"""Real pipes and a stand-in for aplay. No sound."""

import subprocess
import sys

import pytest

import playback


@pytest.fixture
def aplay(monkeypatch):
    real = subprocess.Popen

    def use(code):
        monkeypatch.setattr(playback.subprocess, "Popen", lambda command, **kw: real([sys.executable, "-c", code], **kw))
    return use


def test_plays_everything_then_finishes(aplay, tmp_path):
    out = tmp_path / "pcm"
    aplay(f"import sys; open({str(out)!r}, 'wb').write(sys.stdin.buffer.read())")
    sound = playback.Playback("fake")
    for _ in range(40):
        sound.feed(bytes(3200))
    assert not sound.done()
    sound.finish()
    sound.thread.join(timeout=5)
    assert sound.done() and not sound.failed and out.stat().st_size == 128000


def test_speaker_error(aplay):
    aplay("raise SystemExit(1)")
    sound = playback.Playback("fake")
    sound.finish()
    sound.thread.join(timeout=5)
    assert sound.done() and sound.failed


def test_stop_is_immediate(aplay):
    aplay("import time; time.sleep(30)")
    sound = playback.Playback("fake")
    sound.feed(bytes(3200))
    sound.stop()
    assert sound.done()


def test_chime_is_short_and_never_clips():
    from array import array
    from playback import chime

    samples = array("h", chime())
    assert 0.9 < len(samples) / 16000 < 1.0
    assert 6000 < max(map(abs, samples)) < 20000 and abs(samples[0]) < 50 and abs(samples[-1]) < 200
