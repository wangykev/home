"""Speech decisions on synthetic PCM."""

import math
import sys
from unittest.mock import Mock

import pytest

import meter
from main import SAMPLE_RATE, SAMPLES, WINDOW, WINDOW_MS

QUIET = bytes(WINDOW.size)


@pytest.mark.parametrize("start,end", [(30, 50), (180, 700)])
def test_onset_pause_resume_and_one_end(start, end):
    activity = meter.Activity(end, start)
    for _ in range(start // WINDOW_MS - 1):
        assert activity.step(True) == "SILENCE"
    for _ in range(2):
        assert activity.step(True) == "SPEECH"
        for _ in range(end // WINDOW_MS - 1):
            assert activity.step(False) == "PAUSE"
    assert activity.step(False) == "END"
    assert activity.step(False) == "SILENCE"


def test_isolated_votes_expire():
    activity = meter.Activity(100, 100)
    for vote in (True, False, False) * 100:
        assert activity.step(vote) == "SILENCE"


def test_brief_motion_and_quiet_vad_hangover(config):
    view = meter.Meter(config)
    view.vad.is_speech = Mock(return_value=True)
    loud = WINDOW.pack(*([1000] * SAMPLES))
    faint = WINDOW.pack(*([80] * SAMPLES))
    onset = config["speech"]["start_ms"] // WINDOW_MS
    for frame in [loud] * (onset - 1) + [faint] * (onset * 3):
        view.feed(frame)
    assert not view.starts
    for _ in range(onset):
        view.feed(loud)
    assert view.starts == 1


def test_real_webrtc_detects_one_generated_phrase(cli, monkeypatch, capsys):
    def source(*args, **kwargs):
        yield from [QUIET] * 100
        for i in range(50):
            yield WINDOW.pack(*(
                round(4000 * math.sin(math.tau * (170 + i) * j / SAMPLE_RATE)
                      + 3000 * math.sin(math.tau * 450 * j / SAMPLE_RATE))
                for j in range(SAMPLES)))
        yield from [QUIET] * 150  # Native VAD hangover plus endpoint silence.

    monkeypatch.setattr(meter, "capture", source)
    monkeypatch.setattr(sys.stdout, "isatty", lambda: True)
    assert cli(meter, "--seconds", "3") == 0
    output = capsys.readouterr().out
    assert all(state in output for state in ("SILENCE", "SPEECH", "PAUSE", "END"))
    assert "starts=1" in output and "ends=1" in output


def test_gap_discards_activity(config):
    view = meter.Meter(config)
    with pytest.raises(ValueError):
        view.feed(QUIET[:-1])
    for _ in range(config["speech"]["start_ms"] // WINDOW_MS):
        view.activity.step(True)
    assert view.activity.active
    view.gap()
    assert view.gaps == 1 and view.activity.step(False) == "SILENCE"


def test_preview_overrides_without_capture(cli, config, capsys, monkeypatch):
    monkeypatch.setattr(meter, "capture", lambda *a, **kw: pytest.fail("mic opened"))
    assert cli(meter, "--check-config", "--start-ms", "250") == 0
    out = capsys.readouterr().out
    assert config["ring"]["colors"]["capturing"] in out and "250 ms" in out
    for flags in ([], ["--seconds", "0"], ["--seconds", "61"],
                  ["--seconds", "5", "--mode", "4"], ["--seconds", "5", "--start-ms", "15"]):
        with pytest.raises(SystemExit):
            cli(meter, *flags)
