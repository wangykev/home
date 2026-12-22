"""Exercise the conversation on the real PCM ring with scripted wake and VAD."""

import sys
from struct import pack

import pytest

import session
from main import WINDOW
from voice_config import HERE, settings, validate_conversation

EXAMPLE = HERE / "voice.example.yaml"
QUIET = bytes(WINDOW.size)
LOUD = pack("<h", 1500) * 160


class Keyword:
    def __init__(self):
        self.wakes = self.gaps = 0
        self.trigger = False

    def feed(self, frame, *, armed):
        self.armed = armed
        fire = self.trigger and armed
        self.trigger = False
        self.wakes += int(fire)
        return fire

    def reset(self):
        self.trigger = False

    def gap(self):
        self.gaps += 1
        self.reset()


@pytest.fixture
def setup(monkeypatch):
    config = settings(EXAMPLE)
    model = Keyword()
    audio, events = [], []
    # Keep the real level gate, vote window and silence timing.
    monkeypatch.setattr("meter.webrtcvad.Vad.is_speech", lambda self, frame, rate: frame == LOUD)

    def build(**timing):
        config["conversation"].update(timing)
        return session.Conversation(config, model, lambda turn, pcm: audio.append((turn, pcm)),
                                    lambda state, reason: events.append((state, reason)))

    return build, model, audio, events


def feed(s, count, frame=QUIET, *, wake=False):
    s.detector.trigger = wake
    sample = int.from_bytes(frame[:2], "little", signed=True)
    pair = (sample, 0) if s.config["audio"]["channel"] == "left" else (0, sample)
    stereo = pack("<hh", *pair) * 160
    for mono in s.buffer.feed(stereo * count):
        s.feed(mono)


def test_wake_only_and_exact_no_speech_deadline(setup):
    build, model, audio, events = setup
    s = build()
    feed(s, 300, LOUD)
    assert s.state == "IDLE"
    feed(s, 1, LOUD, wake=True)
    feed(s, 499)
    assert s.state == "LISTENING" and not s.pcm
    feed(s, 1)
    assert events[-1] == ("IDLE", "no speech")
    assert s.turn is None and not audio and len(s.buffer) == 0


def test_continuous_command_short_pause_and_follow_up(setup):
    build, model, audio, events = setup
    s = build()
    feed(s, 100)
    feed(s, 1, wake=True)
    first = s.turn
    feed(s, 17, LOUD)
    assert s.state == "LISTENING"
    feed(s, 1, LOUD)
    assert s.state == "CAPTURING"
    feed(s, 69)
    feed(s, 10, LOUD, wake=True)
    feed(s, 70)
    expected = QUIET * 30 + LOUD * 18 + QUIET * 69 + LOUD * 10 + QUIET * 70
    assert audio == [(first, expected)] and not s.pcm
    assert s.state == "THINKING" and model.wakes == 1
    s.playback_done(first)
    s.reply_started("stale")
    assert s.state == "THINKING"
    s.reply_started(first)
    feed(s, 900, LOUD, wake=True)  # Simulated reply longer than follow-up.
    s.playback_done("stale")
    assert s.state == "SPEAKING" and model.wakes == 1
    s.playback_done(first)
    assert s.state == "FOLLOW_UP" and s.elapsed == len(s.buffer) == 0
    feed(s, 20, LOUD)
    second = s.turn
    assert second and second != first
    feed(s, 70)
    assert audio[1] == (second, LOUD * 20 + QUIET * 70)
    s.reply_started(second)
    s.playback_done(second)
    feed(s, 799)
    assert s.state == "FOLLOW_UP"
    feed(s, 1)
    assert events[-1] == ("IDLE", "follow-up expired")
    feed(s, 40, LOUD)
    assert s.state == "IDLE" and s.completed == 2 and s.follow_ups == 1
    feed(s, 1, wake=True)
    assert s.state == "LISTENING" and model.wakes == 2


def test_no_follow_up_and_no_pre_roll(setup):
    build, model, audio, events = setup
    s = build(follow_up_seconds=0, pre_roll_ms=0)
    feed(s, 100)
    feed(s, 1, wake=True)
    feed(s, 18, LOUD)
    feed(s, 70)
    assert audio == [(s.turn, LOUD * 18 + QUIET * 70)]
    s.reply_started(s.turn)
    s.playback_done(s.turn)
    feed(s, 80, LOUD)
    assert s.state == "IDLE" and s.follow_ups == 0


def test_overrun_cancels_at_exact_buffer_limit(setup):
    build, model, audio, events = setup
    s = build(max_speech_seconds=2)
    feed(s, 100)
    feed(s, 1, wake=True)
    feed(s, 169, LOUD)
    assert len(s.pcm) == 199 * WINDOW.size
    feed(s, 1, LOUD)
    assert events[-1] == ("IDLE", "capture limit")
    assert not s.pcm and not audio and s.turn is None
    feed(s, 1, wake=True)
    assert s.state == "LISTENING"


@pytest.mark.parametrize("during_reply", [False, True])
def test_gap_clears_partial_turn_and_rejects_old_reply(setup, during_reply):
    build, model, audio, events = setup
    s = build()
    feed(s, 1, wake=True)
    old = s.turn
    feed(s, 40, LOUD)
    if during_reply:
        feed(s, 70)
        s.reply_started(old)
    s.gap()
    s.playback_done(old)
    assert s.state == "IDLE" and not s.pcm and not len(s.buffer)
    assert model.gaps == 1 and len(audio) == int(during_reply)


@pytest.mark.parametrize("key,value", [
    ("follow_up_seconds", True), ("follow_up_seconds", -1),
    ("max_speech_seconds", 21), ("max_speech_seconds", 0),
    ("no_speech_timeout_ms", 15), ("pre_roll_ms", 4000),
])
def test_invalid_timing(key, value):
    timing = settings(EXAMPLE)["conversation"]
    timing[key] = value
    with pytest.raises(ValueError):
        validate_conversation(timing)


@pytest.mark.parametrize("channel,pair", [("left", (1500, 0)), ("right", (0, 1500))])
def test_foreground_simulates_reply_then_stops(setup, monkeypatch, capsys, channel, pair):
    _, model, _, _ = setup
    config = settings(EXAMPLE)
    config["audio"]["channel"] = channel

    def source(buffer, device, seconds, *, on_gap):
        model.trigger = True
        yield from buffer.feed(bytes(640))
        yield from buffer.feed(pack("<hh", *pair) * 160 * 30)
        yield from buffer.feed(bytes(640 * 269))
        raise KeyboardInterrupt

    monkeypatch.setattr(session, "capture", source)
    lights = []
    assert session.run(config, model, 10, lights.append) == 130
    assert lights == ["idle", "listening", "capturing", "thinking", "speaking",
                      "follow_up", "idle"]
    output = capsys.readouterr().out
    for state in ("LISTENING", "CAPTURING", "THINKING", "SPEAKING", "FOLLOW_UP"):
        assert state in output
    assert "frames=300 wakes=1 turns=1 follow_ups=0 gaps=0" in output


def test_no_implicit_mic_and_invalid_overrides(monkeypatch):
    monkeypatch.setattr(session, "capture", lambda *a, **kw: pytest.fail("mic opened"))
    for flags in ([], ["--seconds", "0"], ["--seconds", "61"],
                  ["--seconds", "5", "--follow-up-seconds", "-1"],
                  ["--seconds", "5", "--max-speech-seconds", "21"]):
        monkeypatch.setattr(sys, "argv", ["session.py", "--config", str(EXAMPLE), *flags])
        with pytest.raises(SystemExit):
            session.main()
