"""Shared settings for the foreground Voice diagnostics."""

from pathlib import Path
import re

import yaml

from main import WINDOW_MS

HERE = Path(__file__).resolve().parent
COLORS = ("idle", "listening", "capturing", "thinking", "speaking", "follow_up", "muted", "error")


def default_config() -> Path:
    local = HERE / "voice.local.yaml"
    return local if local.exists() else HERE / "voice.example.yaml"


def validate_wake(wake: dict) -> None:
    if not isinstance(wake, dict) or set(wake) != {"model", "sha256", "threshold", "cooldown_ms"}:
        raise ValueError("wake requires model, sha256, threshold and cooldown_ms")
    if not isinstance(wake["model"], str) or Path(wake["model"]).name != "hey_venus.json":
        raise ValueError("wake.model must point to hey_venus.json")
    if not isinstance(wake["sha256"], str) or not re.fullmatch("[a-f0-9]{64}", wake["sha256"]):
        raise ValueError("wake.sha256 must be the model's SHA-256 from report.json")
    threshold = wake["threshold"]
    if type(threshold) not in (int, float) or not 0 < threshold < 1:
        raise ValueError("wake.threshold must be greater than 0 and less than 1")
    ms = wake["cooldown_ms"]
    if type(ms) is not int or not 0 <= ms <= 60000 or ms % WINDOW_MS:
        raise ValueError("wake.cooldown_ms must be 0–60000 in 10 ms steps")


def validate_conversation(values: dict) -> None:
    # All timers use whole frames. Bound the turn buffer even for local overrides.
    limits = {
        "pre_roll_ms": (0, 2000, 10),
        "no_speech_timeout_ms": (10, 60000, 10),
        "max_speech_seconds": (1, 20, 1),
        "follow_up_seconds": (0, 60, 1),
    }
    if not isinstance(values, dict) or set(values) != set(limits):
        raise ValueError(f"conversation requires {', '.join(limits)}")
    for key, (low, high, step) in limits.items():
        value = values[key]
        if type(value) is not int or not low <= value <= high or value % step:
            raise ValueError(f"{key} must be {low}–{high} in steps of {step}")


def validate_speech(speech: dict) -> None:
    keys = {"vad_aggressiveness", "silence_timeout_ms", "min_speech_dbfs", "start_ms"}
    if not isinstance(speech, dict) or set(speech) != keys:
        raise ValueError(f"speech requires exactly {', '.join(sorted(keys))}")
    mode = speech["vad_aggressiveness"]
    if type(mode) is not int or not 0 <= mode <= 3:
        raise ValueError("vad_aggressiveness must be an integer from 0 to 3")
    level = speech["min_speech_dbfs"]
    if type(level) not in (int, float) or not -90 <= level <= 0:
        raise ValueError("min_speech_dbfs must be a number from -90 to 0")
    start = speech["start_ms"]
    if type(start) is not int or not 10 <= start <= 500 or start % WINDOW_MS:
        raise ValueError("start_ms must be 10–500 in 10 ms steps")
    ms = speech["silence_timeout_ms"]
    if type(ms) is not int or not 10 <= ms <= 20000 or ms % WINDOW_MS:
        raise ValueError("silence_timeout_ms must be 10–20000 in 10 ms steps")


def validate_audio(audio):
    if not isinstance(audio, dict) or set(audio) != {"device", "channel"}:
        raise ValueError("audio requires exactly channel, device")
    device = audio["device"]
    if not isinstance(device, str) or not device.strip() or not device.isprintable():
        raise ValueError("audio.device must be a printable ALSA device name")
    if audio["channel"] not in ("left", "right"):
        raise ValueError("audio.channel must be left or right")


def endpoint_settings(path: Path, silence_ms=None, min_dbfs=None, *, alsa=False) -> dict:
    """Manual turns are independent of wake and ring settings."""
    config = yaml.safe_load(path.read_text(encoding="utf-8"))
    if not isinstance(config, dict) or not isinstance(config.get("speech"), dict):
        raise ValueError("Expected speech settings in the Voice YAML")
    speech = config["speech"]
    if silence_ms is not None:
        speech["silence_timeout_ms"] = silence_ms
    if min_dbfs is not None:
        speech["min_speech_dbfs"] = min_dbfs
    validate_speech(speech)
    validate_conversation(config.get("conversation"))
    endpoint = {"speech": speech, "conversation": config["conversation"]}
    if alsa:
        validate_audio(config.get("audio"))
        endpoint["audio"] = config["audio"]
    return endpoint


def settings(path: Path) -> dict:
    """Reject invalid settings before opening ALSA."""
    config = yaml.safe_load(path.read_text(encoding="utf-8"))
    # Keep older speech-only configurations usable with meter.py.
    root = {"audio", "speech", "ring"}
    if isinstance(config, dict) and "wake" in config:
        validate_wake(config["wake"])
        root.add("wake")
    if isinstance(config, dict) and "conversation" in config:
        validate_conversation(config["conversation"])
        root.add("conversation")
    # Older local palettes contain only colors.
    if isinstance(config, dict) and isinstance(config.get("ring"), dict):
        config["ring"].setdefault("breath_ms", 1500)
        config["ring"].setdefault("breath_min_percent", 20)
    for section, keys in (("root", root),
                          ("ring", {"colors", "breath_ms", "breath_min_percent"})):
        values = config if section == "root" else config[section]
        if not isinstance(values, dict) or set(values) != keys:
            raise ValueError(f"{section} requires exactly {', '.join(sorted(keys))}")
    validate_audio(config["audio"])
    validate_speech(config["speech"])
    for key, low, high in (("breath_ms", 1000, 10000), ("breath_min_percent", 1, 100)):
        value = config["ring"][key]
        if type(value) is not int or not low <= value <= high:
            raise ValueError(f"ring.{key} must be an integer from {low} to {high}")
    colors = config["ring"]["colors"]
    if not isinstance(colors, dict) or set(colors) != set(COLORS):
        raise ValueError(f"ring.colors requires {', '.join(COLORS)}")
    for name, color in colors.items():
        if not isinstance(color, str) or not re.fullmatch("#[0-9a-fA-F]{6}", color):
            raise ValueError(f'ring.colors.{name} needs a quoted "#RRGGBB" value')
    return config
