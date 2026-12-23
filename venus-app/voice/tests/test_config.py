"""Validate the file format separately from user preferences."""

import pytest

from voice_config import HERE, settings


def test_shipped_example_is_valid():
    settings(HERE / "voice.example.yaml")


def test_settings_round_trip(config, write_config):
    assert settings(write_config()) == config


def test_legacy_palette_still_loads(config, write_config):
    colors = config["ring"]["colors"]
    config["ring"] = {"colors": colors}
    loaded = settings(write_config())["ring"]
    assert loaded["colors"] == colors
    assert loaded["breath_ms"] > 0 and 0 < loaded["breath_min_percent"] <= 100


@pytest.mark.parametrize("section,key,invalid", [
    ("audio", "channel", ["both"]),
    ("audio", "chanel", ["left"]),
    ("speech", "vad_aggressiveness", [4, True]),
    ("speech", "silence_timeout_ms", [705]),
    ("speech", "min_speech_dbfs", [2]),
    ("speech", "start_ms", [25]),
    ("wake", "threshold", [0, True, float("nan"), 1]),
    ("wake", "cooldown_ms", [-10, 15]),
    ("wake", "sha256", ["broken"]),
    ("wake", "model", ["another.json"]),
    ("conversation", "follow_up_seconds", [True, -1]),
    ("conversation", "max_speech_seconds", [0, 21]),
    ("conversation", "no_speech_timeout_ms", [15]),
    ("conversation", "pre_roll_ms", [4000]),
    ("ring", "colors", [{"idle": "#123456"}]),
    ("ring", "breath_ms", [500, 10001]),
    ("ring", "breath_min_percent", [True, 0, 101]),
])
def test_reject_invalid_settings(config, write_config, section, key, invalid):
    for value in invalid:
        config[section][key] = value
        with pytest.raises(ValueError):
            settings(write_config())


def test_reject_bad_hex(config, write_config):
    config["ring"]["colors"]["idle"] = "#ffaaXX"
    with pytest.raises(ValueError, match="idle"):
        settings(write_config())
