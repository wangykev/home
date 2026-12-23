"""Drive real capture history and turn logic with scripted wake and speech."""

from struct import pack
from unittest.mock import Mock

import pytest

import session
from main import FRAMES_PER_SECOND, SAMPLES, WINDOW, WINDOW_MS

QUIET = bytes(WINDOW.size)
LOUD = pack("<h", 1500) * SAMPLES


@pytest.fixture
def make_session(config, monkeypatch):
    monkeypatch.setattr("meter.webrtcvad.Vad.is_speech", lambda _, frame, rate: frame == LOUD)

    def build(**timing):
        config["conversation"].update(timing)
        detector = Mock(wakes=0, gaps=0)
        detector.feed.return_value = False
        return session.Conversation(config, detector, Mock(), Mock())

    return build


def feed(s, frames=1, frame=QUIET, *, wake=False):
    # Inject a single detection only when the session arms its wake detector.
    s.detector.feed.side_effect = lambda _, armed: wake and armed
    stereo = frame[:2] * 2 * SAMPLES  # Constant test signal on both channels.
    for mono in s.buffer.feed(stereo * frames):
        s.feed(mono)
        wake = False


def speak(s):
    feed(s, s.config["speech"]["start_ms"] // WINDOW_MS, LOUD)


def finish(s):
    feed(s, s.config["speech"]["silence_timeout_ms"] // WINDOW_MS)
    assert s.state == "THINKING"
    return s.turn


@pytest.mark.parametrize("wait_ms", [100, 1200])
def test_only_a_wake_opens_the_speech_window(make_session, wait_ms):
    s = make_session(no_speech_timeout_ms=wait_ms)
    speak(s)
    assert s.state == "IDLE"
    feed(s, wake=True)
    feed(s, wait_ms // WINDOW_MS - 1)
    assert s.state == "LISTENING" and not s.pcm
    feed(s)
    assert s.state == "IDLE" and s.turn is None and not s.buffer
    s.on_audio.assert_not_called()


@pytest.mark.parametrize("pre_ms", [0, 300])
def test_pre_roll_pause_resume_and_single_delivery(make_session, pre_ms):
    s = make_session(pre_roll_ms=pre_ms)
    pre = pre_ms // WINDOW_MS
    onset = s.config["speech"]["start_ms"] // WINDOW_MS
    end = s.config["speech"]["silence_timeout_ms"] // WINDOW_MS
    feed(s, pre)
    feed(s, wake=True)
    feed(s, onset - 1, LOUD)
    assert s.state == "LISTENING"
    feed(s, frame=LOUD)
    feed(s, end - 1)
    assert s.state == "CAPTURING"
    feed(s, frame=LOUD, wake=True)
    turn = finish(s)
    expected = QUIET * pre + LOUD * onset + QUIET * (end - 1) + LOUD + QUIET * end
    s.on_audio.assert_called_once()
    delivered, pcm = s.on_audio.call_args.args
    assert delivered == turn and pcm == expected
    assert not s.pcm and not s.buffer


@pytest.mark.parametrize("seconds", [0, 1, 4])
def test_follow_up_starts_only_after_matching_playback(make_session, seconds):
    s = make_session(follow_up_seconds=seconds)
    feed(s, wake=True)
    speak(s)
    turn = finish(s)
    s.playback_done(turn)
    s.reply_started("stale")
    assert s.state == "THINKING"
    s.reply_started(turn)
    window = seconds * FRAMES_PER_SECOND
    feed(s, window + 1, LOUD, wake=True)
    s.playback_done("stale")
    assert s.state == "SPEAKING" and not s.detector.feed.call_args.kwargs["armed"]
    s.playback_done(turn)
    if window:
        feed(s, window - 1)
        assert s.state == "FOLLOW_UP"
        feed(s)
    assert s.state == "IDLE"
    speak(s)
    assert s.state == "IDLE" and s.completed == 1


def test_follow_up_uses_fresh_audio_and_turn(make_session):
    s = make_session()
    feed(s, wake=True)
    speak(s)
    first = finish(s)
    s.reply_started(first)
    feed(s, 20, LOUD)
    s.playback_done(first)
    assert not s.buffer
    speak(s)
    second = finish(s)
    assert second and second != first and s.follow_ups == 1
    assert s.on_audio.call_count == 2


def test_capture_limit_counts_pre_roll(make_session):
    s = make_session(max_speech_seconds=1)
    pre = s.config["conversation"]["pre_roll_ms"] // WINDOW_MS
    feed(s, pre)
    feed(s, wake=True)
    feed(s, FRAMES_PER_SECOND - pre - 1, LOUD)
    assert s.state == "CAPTURING"
    feed(s, frame=LOUD)
    assert s.state == "IDLE" and not s.pcm and s.turn is None
    s.on_audio.assert_not_called()
    feed(s, wake=True)
    assert s.state == "LISTENING"


@pytest.mark.parametrize("during_reply", [False, True])
def test_gap_discards_history_and_stale_reply(make_session, during_reply):
    s = make_session()
    feed(s, wake=True)
    old = s.turn
    speak(s)
    if during_reply:
        s.reply_started(finish(s))
    s.gap()
    s.playback_done(old)
    assert s.state == "IDLE" and not s.pcm and not s.buffer
    s.detector.gap.assert_called_once()
    assert s.on_audio.call_count == int(during_reply)


@pytest.mark.parametrize("channel", ["left", "right"])
def test_foreground_simulates_reply_and_stops(config, monkeypatch, channel):
    config["audio"]["channel"] = channel
    pair = (1500, 0) if channel == "left" else (0, 1500)
    monkeypatch.setattr("meter.webrtcvad.Vad.is_speech", lambda _, frame, rate: frame == LOUD)
    detector = Mock(wakes=1, gaps=0)
    detector.feed.return_value = True

    def source(buffer, *args, **kwargs):
        yield from buffer.feed(bytes(2 * WINDOW.size))
        detector.feed.return_value = False
        yield from buffer.feed(pack("<hh", *pair) * SAMPLES * 20)
        yield from buffer.feed(bytes(2 * WINDOW.size * 2 * FRAMES_PER_SECOND))
        raise KeyboardInterrupt

    monkeypatch.setattr(session, "capture", source)
    lights = []
    assert session.run(config, detector, 3, lights.append) == 130
    assert lights == ["idle", "listening", "capturing", "thinking", "speaking", "follow_up", "idle"]


def test_no_implicit_mic_or_invalid_overrides(cli, monkeypatch):
    monkeypatch.setattr(session, "capture", lambda *a, **kw: pytest.fail("mic opened"))
    for flags in ([], ["--seconds", "0"], ["--seconds", "61"],
                  ["--seconds", "5", "--follow-up-seconds", "-1"],
                  ["--seconds", "5", "--max-speech-seconds", "21"]):
        with pytest.raises(SystemExit):
            cli(session, *flags)
