"""Deterministic detector and terminal tests. No mic or private model required."""

import json
from struct import pack
import sys

import pytest
import yaml

import wake
from voice_config import HERE, settings

EXAMPLE = HERE / "voice.example.yaml"
FRAME = bytes(320)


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


def test_stride_crossing_and_cooldown():
    model = FakeModel()
    detector = wake.Detector(model, .98, 300)

    def feed(score, frames):
        model.value = score
        return sum(detector.feed(FRAME) for _ in range(frames))

    assert feed(.98, 12) == 0
    assert feed(.99, 3) == 1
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


@pytest.mark.parametrize("key,value", [
    ("threshold", 0), ("threshold", True), ("threshold", float("nan")),
    ("threshold", 1), ("cooldown_ms", -10), ("cooldown_ms", 15),
    ("sha256", "broken"), ("model", "another.json"),
])
def test_invalid_config(tmp_path, key, value):
    config = settings(EXAMPLE)
    config["wake"][key] = value
    path = tmp_path / "voice.yaml"
    path.write_text(yaml.safe_dump(config))
    with pytest.raises(ValueError):
        settings(path)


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


def test_config_check_and_guards_never_capture(monkeypatch, capsys):
    model = FakeModel()
    monkeypatch.setattr(wake, "capture", lambda *a, **kw: pytest.fail("mic opened"))
    monkeypatch.setattr(wake, "load_model", lambda *_: model)
    args = ["wake.py", "--config", str(EXAMPLE)]
    monkeypatch.setattr(sys, "argv", args + ["--check-config"])
    assert wake.main() == 0 and model.closed and model.calls > 90
    assert "mic disabled" in capsys.readouterr().out
    for flags in ([], ["--seconds", "0"], ["--seconds", "61"],
                  ["--seconds", "5", "--threshold", "nan"], ["--seconds", "5", "--check-config"]):
        monkeypatch.setattr(sys, "argv", args + flags)
        with pytest.raises(SystemExit):
            wake.main()


def test_foreground_meter_and_cleanup(monkeypatch, capsys):
    model = FakeModel()
    model.value = .95
    buffers = []

    def source(buffer, device, seconds, *, on_gap):
        buffers.append(buffer)
        assert seconds == 1
        yield from buffer.feed(bytes(640*100))

    monkeypatch.setattr(wake, "capture", source)
    monkeypatch.setattr(wake, "load_model", lambda *_: model)
    monkeypatch.setattr(sys.stdout, "isatty", lambda: True)
    monkeypatch.setattr(sys, "argv", ["wake.py", "--config", str(EXAMPLE),
                                    "--seconds", "1", "--threshold", ".90"])
    assert wake.main() == 0 and model.closed and len(buffers[0]) == 0
    output = capsys.readouterr().out
    assert "WAKE" in output and "COOLDOWN" in output and "1s=0.9500" in output
    assert "frames=100 wakes=1 peak=0.9500 gaps=0" in output


def test_compare_one_stream_two_channels(monkeypatch, capsys):
    models = [FakeModel(), FakeModel()]
    models[1].value = .99
    available = iter(models)
    buffers = []

    def source(buffer, device, seconds, *, on_gap):
        assert seconds == 35
        buffers.append(buffer)
        frame = pack("<hh", 16384, 0) * 160
        # Exercise a split inside a sample and clipping on the right only.
        raw = pack("<hh", 16384, -32768) + frame[4:]
        yield from buffer.feed(raw[:1])
        yield from buffer.feed(raw[1:])
        yield from buffer.feed(frame * 499)
        buffer.reset()
        on_gap()
        for _ in range(6):
            yield from buffer.feed(frame * 500)

    monkeypatch.setattr(wake, "capture", source)
    monkeypatch.setattr(wake, "load_model", lambda *_: next(available))
    monkeypatch.setattr(sys, "argv", ["wake.py", "--compare", "--config", str(EXAMPLE)])
    assert wake.main() == 0
    assert len(buffers) == 1 and not buffers[0].left and not buffers[0].right
    assert all(m.closed and m.resets == 1 for m in models)
    output = capsys.readouterr().out
    assert output.count("L score=0.0000 rms=-6.0dBFS clips=0 wakes=0") == 7
    assert "R score=0.9900 rms=-49.0dBFS clips=1 wakes=1" in output
    assert output.count("R score=0.9900 rms=-infdBFS clips=0") == 6
    assert "frames=3500 left=0 right=2 gaps=1" in output
