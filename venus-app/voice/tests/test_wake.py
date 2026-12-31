"""Deterministic detector and terminal tests. No mic or private model required."""

import json
from struct import pack
import sys

import pytest

import wake
from main import FRAMES_PER_SECOND, SAMPLES, WINDOW

FRAME = bytes(WINDOW.size)


class FakeModel:
    stride = 3
    sliding_window_size = 5

    def __init__(self):
        self.calls = self.resets = 0
        self.value = 0.
        self.closed = False

    def process_streaming_prob(self, features):
        self.calls += 1
        return self.value if self.calls % self.stride == 0 else 0.

    def reset(self):
        self.calls = 0
        self.resets += 1

    def close(self):
        self.closed = True


@pytest.mark.parametrize("threshold", [.45, .98])
def test_stride_crossing_and_cooldown(threshold):
    model = FakeModel()
    detector = wake.Detector(model, threshold, 300)

    def feed(score, frames):
        model.value = score
        return sum(detector.feed(FRAME) for _ in range(frames))

    assert feed(threshold, 12) == 0
    assert feed(threshold + .01, 3) == 1
    assert feed(.01, 6) == 0
    assert feed(.995, 60) == 0  # Crossing during cooldown stays suppressed.
    assert detector.score == detector.peak == .995
    assert feed(.1, 6) == 0
    assert feed(.99, 60) == 1  # No repeats from placeholder zeros.
    assert detector.wakes == 2


def test_gap_resets_both_histories():
    model = FakeModel()
    detector = wake.Detector(model, .98, 2000)
    with pytest.raises(ValueError):
        detector.feed(FRAME[:-1])
    frontend = detector.frontend
    model.value = .99
    for _ in range(20):
        detector.feed(FRAME)
    detector.gap()
    assert detector.frontend is not frontend and model.resets == 1
    assert detector.features == detector.score == 0 and not detector.above
    assert detector.gaps == detector.wakes == 1 and detector.frames == 20
    for _ in range(20):
        assert not detector.feed(FRAME)  # Preserve cooldown after reconnect.


def test_wrong_model_and_corrupt_binary_rejected_before_native_load(tmp_path, monkeypatch):
    monkeypatch.setattr(wake.MicroWakeWord, "from_config", lambda *_: pytest.fail("loaded model"))
    path = tmp_path / "hey_venus.json"
    spec = dict(type="micro", version=2, wake_word="Venus", model="hey_venus.tflite",
                micro=dict(feature_step_size=10, sliding_window_size=5, probability_cutoff=.98))
    path.write_text(json.dumps(spec))
    with pytest.raises(ValueError, match="Hey Venus"):
        wake.load_model(path, "0"*64)
    spec["wake_word"] = "Hey Venus"
    path.write_text(json.dumps(spec))
    (tmp_path / spec["model"]).write_bytes(b"wrong")
    with pytest.raises(ValueError, match="SHA-256"):
        wake.load_model(path, "0"*64)


def test_config_check_and_guards_never_capture(cli, monkeypatch, capsys):
    model = FakeModel()
    monkeypatch.setattr(wake, "capture", lambda *a, **kw: pytest.fail("mic opened"))
    monkeypatch.setattr(wake, "load_model", lambda *_: model)
    assert cli(wake, "--check-config") == 0
    assert model.closed and model.calls and "mic disabled" in capsys.readouterr().out
    for flags in ([], ["--seconds", "0"], ["--seconds", "61"],
                  ["--seconds", "5", "--threshold", "nan"], ["--seconds", "5", "--check-config"]):
        with pytest.raises(SystemExit):
            cli(wake, *flags)


def test_foreground_meter_and_cleanup(cli, monkeypatch, capsys):
    model = FakeModel()
    model.value = .75
    buffers = []

    def source(buffer, device, seconds, *, on_gap):
        buffers.append(buffer)
        assert seconds == 1
        yield from buffer.feed(bytes(2 * WINDOW.size * FRAMES_PER_SECOND))

    monkeypatch.setattr(wake, "capture", source)
    monkeypatch.setattr(wake, "load_model", lambda *_: model)
    monkeypatch.setattr(sys.stdout, "isatty", lambda: True)
    assert cli(wake, "--seconds", "1", "--threshold", ".70") == 0
    assert model.closed and not buffers[0]
    output = capsys.readouterr().out
    assert "WAKE" in output and "COOLDOWN" in output and "wakes=1" in output


def test_compare_one_stream_two_channels(cli, monkeypatch, capsys):
    models = [FakeModel(), FakeModel()]
    models[1].value = .99
    available = iter(models)
    buffers = []

    def source(buffer, device, seconds, *, on_gap):
        buffers.append(buffer)
        frame = pack("<hh", 16384, 0) * SAMPLES
        # Exercise a split inside a sample and clipping on the right only.
        raw = pack("<hh", 16384, -32768) + frame[4:]
        yield from buffer.feed(raw[:1])
        yield from buffer.feed(raw[1:])
        half = seconds * FRAMES_PER_SECOND // 2
        yield from buffer.feed(frame * (half - 1))
        buffer.reset()
        on_gap()
        yield from buffer.feed(frame * (seconds * FRAMES_PER_SECOND - half))

    monkeypatch.setattr(wake, "capture", source)
    monkeypatch.setattr(wake, "load_model", lambda *_: next(available))
    assert cli(wake, "--compare") == 0
    assert len(buffers) == 1 and not buffers[0].left and not buffers[0].right
    assert all(m.closed and m.resets == 1 for m in models)
    output = capsys.readouterr().out
    assert "clips=1" in output and "left=0 right=2" in output and "gaps=1" in output
