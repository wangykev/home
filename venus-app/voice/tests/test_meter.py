"""Speech timing and live-meter checks without a microphone or recordings."""

import math
import sys

import pytest
import yaml

import main
import meter
from voice_config import COLORS, HERE

EXAMPLE = HERE / "voice.example.yaml"
SILENCE = bytes(320)


def test_start_pause_resume_and_one_end():
    activity = meter.Activity(700, 100)
    assert [activity.step(v) for v in [True] * 9 + [False] * 5] == ["SILENCE"] * 14
    assert activity.step(True) == "SPEECH"
    assert [activity.step(False) for _ in range(69)] == ["PAUSE"] * 69
    assert activity.step(True) == "SPEECH"
    assert activity.quiet_ms == 0
    assert [activity.step(False) for _ in range(69)] == ["PAUSE"] * 69
    assert activity.step(False) == "END"
    assert activity.step(False) == "SILENCE"


def test_isolated_votes_expire():
    activity = meter.Activity(100, 100)
    for vote in (True, False, False) * 100:
        assert activity.step(vote) == "SILENCE"


def test_motion_spikes_and_quiet_vad_hangover_do_not_start_speech():
    view = meter.Meter(meter.settings(EXAMPLE))
    # Worst case for the level and duration checks: WebRTC never goes negative.
    class AlwaysPositive:
        def is_speech(self, frame, rate):
            return True

    view.vad = AlwaysPositive()
    quiet = main.WINDOW.pack(*([80, -80] * 80))
    loud = main.WINDOW.pack(*([1000, -1000] * 80))
    for frame in ([loud] * 5 + [quiet] * 20) * 4:
        view.feed(frame)
    assert view.starts == 0
    for _ in range(17):
        view.feed(loud)
    assert view.starts == 0
    view.feed(loud)
    assert view.starts == 1
    for _ in range(70):
        view.feed(SILENCE)
    assert view.ends == 1


def test_real_webrtc_meter(monkeypatch, capsys):
    # Exercise the native binding with generated tones, then enough silence
    # for WebRTC's own hangover and our additional endpoint timeout.
    def source(*args, **kwargs):
        yield from [SILENCE] * 100
        for i in range(50):
            yield main.WINDOW.pack(*(
                round(4000 * math.sin(2 * math.pi * (170 + i) * j / 16000)
                      + 3000 * math.sin(2 * math.pi * 450 * j / 16000))
                for j in range(160)
            ))
        yield from [SILENCE] * 150

    monkeypatch.setattr(meter, "capture", source)
    monkeypatch.setattr(sys.stdout, "isatty", lambda: True)
    monkeypatch.setattr(sys, "argv", ["meter.py", "--config", str(EXAMPLE), "--seconds", "3"])
    assert meter.main() == 0
    output = capsys.readouterr().out
    for label in ("SILENCE", "SPEECH", "PAUSE", "END", "dBFS"):
        assert label in output
    assert "Mic off | frames=300 starts=1 ends=1 gaps=0" in output


def test_frame_size_and_discontinuity(monkeypatch):
    view = meter.Meter(meter.settings(EXAMPLE))
    with pytest.raises(ValueError):
        view.feed(SILENCE[:-1])
    previous = view.vad
    for _ in range(view.activity.required):
        view.activity.step(True)
    assert view.activity.active

    def reads(*args):
        yield b"\x01"

    monkeypatch.setattr(main, "read_pcm", reads)
    monkeypatch.setattr(main.time, "sleep", lambda _: None)
    with pytest.raises(RuntimeError, match="ended early"):
        list(main.capture(main.CaptureBuffer(), "fake", 1, on_gap=view.gap))
    assert view.vad is not previous
    assert view.gaps == 2 and not view.activity.active
    assert view.activity.step(False) == "SILENCE"


@pytest.mark.parametrize("section,key,value", [
    ("speech", "vad_aggressiveness", 4),
    ("speech", "vad_aggressiveness", True),
    ("speech", "silence_timeout_ms", 705),
    ("speech", "min_speech_dbfs", 2),
    ("speech", "start_ms", 25),
    ("audio", "channel", "both"),
    ("ring", "colors", {"idle": "#123456"}),
    ("ring", "breath_ms", 500),
    ("ring", "breath_ms", 10001),
    ("ring", "breath_min_percent", True),
    ("ring", "breath_min_percent", 0),
    ("ring", "breath_min_percent", 101),
    ("ring", "colors", {name: "#ffaaXX" for name in COLORS}),
    ("audio", "chanel", "right"),
])
def test_invalid_settings(tmp_path, section, key, value):
    config = meter.settings(EXAMPLE)
    config[section][key] = value
    path = tmp_path / "bad.yaml"
    path.write_text(yaml.safe_dump(config))
    with pytest.raises(ValueError):
        meter.settings(path)


def test_old_ring_palette_uses_default_breath(tmp_path):
    config = meter.settings(EXAMPLE)
    config["ring"] = {"colors": config["ring"]["colors"]}
    path = tmp_path / "old.yaml"
    path.write_text(yaml.safe_dump(config))
    assert meter.settings(path)["ring"] == dict(config["ring"], breath_ms=1500, breath_min_percent=20)


def test_preview_and_duration_guard_do_not_capture(tmp_path, monkeypatch, capsys):
    monkeypatch.setattr(meter, "capture", lambda *a, **kw: pytest.fail("opened mic"))
    config = meter.settings(EXAMPLE)
    config["ring"]["colors"]["capturing"] = "#FFAA11"
    path = tmp_path / "custom.yaml"
    path.write_text(yaml.safe_dump(config))
    monkeypatch.setattr(sys, "argv", [
        "meter.py", "--check-config", "--config", str(path), "--start-ms", "250",
    ])
    assert meter.main() == 0
    output = capsys.readouterr().out
    assert "#FFAA11" in output and "start 250 ms" in output
    for args in ([], ["--seconds", "0"], ["--seconds", "61"],
                 ["--seconds", "5", "--mode", "4"], ["--seconds", "5", "--start-ms", "15"]):
        monkeypatch.setattr(sys, "argv", ["meter.py", *args])
        with pytest.raises(SystemExit):
            meter.main()


def test_longer_start_filters_brief_noises():
    activity = meter.Activity(700, 180)
    for vote in [True] * 12 + [False] * 25 + [True] * 17:
        assert activity.step(vote) == "SILENCE"
    assert activity.step(True) == "SPEECH"
