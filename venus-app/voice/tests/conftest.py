"""Each test gets its own settings. Only the example smoke test reads project YAML."""

import sys

import pytest
import yaml

import main


@pytest.fixture
def config():
    return {
        "audio": dict(device="fake", channel="left"),
        "wake": dict(model="hey_venus.json", sha256="0" * 64, threshold=.8, cooldown_ms=300),
        "speech": dict(vad_aggressiveness=2, min_speech_dbfs=-40, start_ms=60,
                       silence_timeout_ms=120),
        "conversation": dict(pre_roll_ms=50, no_speech_timeout_ms=500,
                             max_speech_seconds=3, follow_up_seconds=1),
        "ring": dict(breath_ms=2000, breath_min_percent=25, colors=dict(
            idle="#000000", listening="#123456", capturing="#0000FF", thinking="#FF0000",
            speaking="#00FF00", follow_up="#00FFFF", muted="#AB0000", error="#FF8000")),
    }


@pytest.fixture
def write_config(config, tmp_path):
    def write():
        path = tmp_path / "voice.yaml"
        path.write_text(yaml.safe_dump(config))
        return path

    return write


@pytest.fixture
def cli(write_config, monkeypatch):
    """Exercise the real CLI parser. Fail before any accidental ALSA access."""
    monkeypatch.setattr(main, "read_pcm", lambda *_: pytest.fail("unexpected mic access"))

    def run(module, *args):
        monkeypatch.setattr(sys, "argv", [module.__name__, "--config", str(write_config()), *args])
        return module.main()

    return run
