"""Drive real capture history and turn logic with scripted wake and speech."""

from concurrent.futures import Future
import json
from struct import pack
from types import SimpleNamespace
from unittest.mock import Mock

import pytest

import session
from benchmark.handsfree import HandsFree
from core_link import Channel
from main import FRAMES_PER_SECOND, SAMPLES, WINDOW, WINDOW_MS

QUIET = bytes(WINDOW.size)
LOUD = pack("<h", 1500) * SAMPLES


@pytest.fixture
def make_session(config, monkeypatch):
    monkeypatch.setattr("meter.webrtcvad.Vad.is_speech", lambda _, frame, rate: frame == LOUD)

    def build(*, online=False, **timing):
        config["conversation"].update(timing)
        link = SimpleNamespace(channel=Channel()) if online else None
        detector = Mock(wakes=0, gaps=0)
        detector.feed.return_value = False
        return session.Conversation(config, detector, Mock(), Mock(), link)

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


@pytest.mark.parametrize("online", [False, True])
def test_capture_limit_counts_pre_roll_and_streamed_audio(make_session, online):
    s = make_session(online=online, max_speech_seconds=1)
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


def test_streams_full_batches_before_end_and_flushes_tail(make_session):
    s = make_session(online=True)
    ch = s.channel
    feed(s, FRAMES_PER_SECOND)
    assert ch.take() is None
    feed(s, wake=True)
    turn = s.turn
    assert json.loads(ch.take()) == dict(type="wake", session_id=turn, reason="wake_word")
    assert ch.take() is None
    speak(s)
    assert json.loads(ch.take())["type"] == "audio_start"
    expected = QUIET * (s.config["conversation"]["pre_roll_ms"] // WINDOW_MS)
    expected += LOUD * (s.config["speech"]["start_ms"] // WINDOW_MS)
    batches = list(iter(ch.take, None))
    batch = 5 * WINDOW.size  # Voice v1 sends 50 ms of mono PCM.
    assert len(batches) == len(expected) // batch > 0
    finish(s)
    *remaining, end = iter(ch.take, None)
    batches.extend(remaining)
    assert all(len(b) == batch for b in batches[:-1])
    assert 0 < len(batches[-1]) <= batch
    expected += QUIET * (s.config["speech"]["silence_timeout_ms"] // WINDOW_MS)
    assert b"".join(batches) == expected
    assert json.loads(end) == dict(type="audio_end", session_id=turn)
    s.on_audio.assert_not_called()


@pytest.fixture
def awaiting_ack(make_session):
    s = make_session(online=True)
    feed(s, wake=True)
    speak(s)
    turn = finish(s)
    ch = s.channel
    messages = list(iter(ch.take, None))
    size = sum(len(m) for m in messages if isinstance(m, bytes))
    return s, dict(type="done", session_id=turn, audio_bytes=size)


def test_mismatched_count_cancels_turn(awaiting_ack):
    s, reply = awaiting_ack
    reply["audio_bytes"] += WINDOW.size
    s.channel.receive(json.dumps(reply))
    feed(s)
    assert s.state == "IDLE" and s.turn is None and not s.acknowledged


def test_ack_then_follow_up_and_cancellation(awaiting_ack):
    s, reply = awaiting_ack
    ch, turn = s.channel, s.turn
    ch.receive(json.dumps(reply))
    feed(s)
    assert s.acknowledged
    s.reply_started(turn)
    s.playback_done(turn)
    assert ch.take() is None
    speak(s)
    assert s.turn != turn
    for kind in ("wake", "audio_start"):
        msg = json.loads(ch.take())
        assert msg["type"] == kind and msg["reason"] == "follow_up" and msg["session_id"] == s.turn
    s.gap()
    assert json.loads(ch.take())["type"] == "cancel" and ch.take() is None


def test_disconnect_requires_fresh_wake(make_session):
    s = make_session(online=True)
    feed(s, wake=True)
    speak(s)
    s.channel.drop()
    s.link.channel = None
    feed(s, frame=LOUD, wake=True)
    assert not s.pcm and not s.buffer and s.turn is None
    s.link.channel = Channel()
    speak(s)
    assert s.state == "IDLE" and s.channel.take() is None
    feed(s, wake=True)
    assert json.loads(s.channel.take())["type"] == "wake"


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
    for flags in ([], ["--check-config", "--whisper"], ["--seconds", "5", "--whisper", "--core"],
                  ["--seconds", "0"], ["--seconds", "61"], ["--check-config", "--core"],
                  ["--seconds", "5", "--follow-up-seconds", "-1"],
                  ["--seconds", "5", "--max-speech-seconds", "21"]):
        with pytest.raises(SystemExit):
            cli(session, *flags)


@pytest.mark.parametrize("gap, text, expected", [
    (False, "lights on", "FOLLOW_UP"),
    (True, "late reply", "IDLE"),
    (False, "", "IDLE"),
])
def test_whisper_result_opens_only_a_fresh_window(make_session, capsys, gap, text, expected):
    future = Future()
    whisper = HandsFree(lambda pcm: future)
    s = make_session(follow_up_seconds=1)
    s.on_audio = whisper.submit
    feed(s, wake=True)
    speak(s)
    finish(s)
    if gap:
        s.gap()
    # A slow decode must not use up the window or leak audio into follow-up.
    for frame in s.buffer.feed(LOUD * 2 * (FRAMES_PER_SECOND + 1)):
        whisper.feed(s, frame)
    assert s.state != "FOLLOW_UP"
    future.set_result((text, 100, 0, 0))
    whisper.feed(s, QUIET)
    assert s.state == expected and not s.buffer
    assert ("WHISPER" in capsys.readouterr().out) == (expected == "FOLLOW_UP")
    if expected == "FOLLOW_UP":
        feed(s, FRAMES_PER_SECOND)
        assert s.state == "IDLE"


def test_chat_sends_only_final_text_and_waits_for_matching_answer(make_session, capsys):
    wire = Channel()
    future = Future()
    whisper = HandsFree(lambda _: future, wire)
    s = make_session(follow_up_seconds=1)
    s.on_audio = whisper.submit

    def ask(prompt):
        speak(s)
        turn = finish(s)
        assert json.loads(wire.take()) == {"type": "heard", "session_id": turn}
        assert wire.take() is None
        future.set_result((prompt, 100, 0, 0))
        whisper.feed(s, QUIET)
        assert wire.take() == json.dumps(dict(type="ask", session_id=turn, reason=s.reason, text=prompt))
        return turn

    feed(s, wake=True)
    first = ask("Name a city")
    wire.receive(json.dumps(dict(type="done", session_id="late", answer="stale")))
    for _ in range(FRAMES_PER_SECOND):
        whisper.feed(s, QUIET)
    assert s.state == "THINKING"
    wire.receive(json.dumps(dict(type="done", session_id=first, answer="Paris")))
    whisper.feed(s, QUIET)
    assert s.state == "FOLLOW_UP" and "Paris" in capsys.readouterr().out
    future = Future()
    second = ask("Where is it?")
    assert second != first and s.reason == "follow_up"
    s.gap()
    wire.receive(json.dumps(dict(type="done", session_id=second, answer="stale")))
    whisper.feed(s, QUIET)
    assert s.state == "IDLE" and "stale" not in capsys.readouterr().out
    assert json.loads(wire.take())["type"] == "reset"


def test_gemini_requires_explicit_exclusive_mode(cli):
    for flags in (["--gemini", "--check-config"], ["--seconds", "5", "--whisper", "--gemini"],
                  ["--seconds", "5", "--core", "--gemini"], ["--seconds", "5", "--gemini", "--venus"],
                  ["--venus", "--check-config"], ["--seconds", "5", "--button"]):
        with pytest.raises(SystemExit):
            cli(session, *flags)


class FakeSound:
    def __init__(self):
        self.pcm, self.finished, self.stopped, self.failed, self.over = b"", False, False, False, False

    def feed(self, pcm):
        self.pcm += pcm

    def finish(self):
        self.finished = True

    def stop(self):
        self.stopped = True

    def done(self):
        return self.over


@pytest.fixture
def spoken(make_session):
    """A turn whose answer has arrived and is about to be spoken."""
    wire, future, sounds = Channel(), Future(), []

    def play():
        sounds.append(FakeSound())
        return sounds[-1]

    whisper = HandsFree(lambda _: future, wire, play)
    s = make_session(follow_up_seconds=1)
    s.on_audio = whisper.submit
    feed(s, wake=True)
    speak(s)
    turn = finish(s)
    future.set_result(("Name a city", 100, 0, 0))
    whisper.feed(s, QUIET)
    assert [json.loads(wire.take())["type"] for _ in range(2)] == ["heard", "ask"]
    wire.receive(json.dumps(dict(type="done", session_id=turn, answer="Paris", speech=True)))
    whisper.feed(s, QUIET)
    assert s.state == "SPEAKING" and not sounds
    return SimpleNamespace(wire=wire, whisper=whisper, s=s, turn=turn, sounds=sounds,
                           end=lambda **why: wire.receive(json.dumps(dict(type="tts_end", session_id=turn, **why))))


def test_follow_up_opens_only_after_playback(spoken):
    r = spoken
    r.wire.receive(b"ab")
    r.whisper.feed(r.s, LOUD)
    r.wire.receive(b"cd")
    r.end()
    r.whisper.feed(r.s, LOUD)
    [sound] = r.sounds
    assert sound.pcm == b"abcd" and sound.finished
    for _ in range(FRAMES_PER_SECOND):
        r.whisper.feed(r.s, LOUD)  # Venus's own voice in the mic.
    assert r.s.state == "SPEAKING" and not r.s.buffer
    sound.over = True
    r.whisper.feed(r.s, QUIET)
    assert r.s.state == "FOLLOW_UP"
    played = json.loads(r.wire.take())
    times = played.pop("times")
    assert played == {"type": "played", "session_id": r.turn}
    assert times["pause"] == 120 and times["whisper"] == 100
    assert 0 <= times["text"] <= times["answer"] <= times["sound"] <= times["playing"] <= times["word"]


@pytest.mark.parametrize("problem", ["credit", "speaker", "stall"])
def test_speech_problems_keep_the_conversation(spoken, monkeypatch, capsys, problem):
    r = spoken
    if problem == "credit":
        r.end(reason="ElevenLabs credits used up")
    elif problem == "speaker":
        r.wire.receive(b"ab")
        r.whisper.feed(r.s, QUIET)
        r.sounds[0].over = r.sounds[0].failed = True
    else:
        now = r.whisper.asked
        monkeypatch.setattr("benchmark.handsfree.monotonic", lambda: now + 16)
    r.whisper.feed(r.s, QUIET)
    assert r.s.state == "FOLLOW_UP" and not r.whisper.speaking
    assert {"credit": "credits used up", "speaker": "speaker failed", "stall": "timed out"}[problem] in capsys.readouterr().out


def test_gap_silences_speech_and_late_audio(spoken):
    r = spoken
    r.wire.receive(b"ab")
    r.whisper.feed(r.s, QUIET)
    r.s.gap()
    r.whisper.feed(r.s, QUIET)
    assert r.sounds[0].stopped and r.s.state == "IDLE" and json.loads(r.wire.take())["type"] == "reset"
    r.wire.receive(b"cd")  # Already on its way when Core heard the reset.
    r.end(reason="stopped")
    assert r.wire.audio(r.turn) == (b"", None) and not r.wire.speech
    with pytest.raises(ValueError):
        r.wire.receive(b"ef")


@pytest.fixture
def always(make_session):
    """A Voice that follows Core through restarts, with its first question sent."""
    link = SimpleNamespace(channel=Channel())
    future = Future()
    future.set_result(("My secret question", 100, 0, 0))
    whisper = HandsFree(lambda _: future, link.channel, link=link, words=False)
    s = make_session(follow_up_seconds=1)
    s.on_audio = whisper.submit

    def ask():
        feed(s, wake=True)
        speak(s)
        turn = finish(s)
        whisper.feed(s, QUIET)
        return turn

    return SimpleNamespace(link=link, whisper=whisper, s=s, ask=ask, turn=ask())


def test_always_on_survives_a_core_restart(always):
    r = always
    old = r.link.channel
    old.drop()  # Failed, but not replaced yet.
    r.s.detector.feed.side_effect = lambda _, armed: armed
    for _ in range(3):
        r.whisper.feed(r.s, LOUD)
    assert r.s.state == "IDLE" and r.s.turn is None and not r.s.buffer
    assert [c.args[0] for c in r.s.notify.call_args_list][-2:] == ["IDLE", "ERROR"]
    r.link.channel = Channel()
    r.s.detector.feed.side_effect = lambda _, armed: False
    r.whisper.feed(r.s, QUIET)
    assert r.s.notify.call_args.args[0] == "IDLE"
    assert r.link.channel.take() is None  # Never asks the old question again.
    turn = r.ask()
    assert turn != r.turn and json.loads(r.link.channel.take())["session_id"] == turn


def test_always_on_drops_only_a_slow_answer(always, monkeypatch):
    r = always
    r.link.channel.take()
    late = r.whisper.deadline + 1
    monkeypatch.setattr("benchmark.handsfree.monotonic", lambda: late)
    r.whisper.feed(r.s, QUIET)
    assert r.s.state == "IDLE"
    r.whisper.feed(r.s, QUIET)
    assert json.loads(r.link.channel.take()) == {"type": "reset", "session_id": None}
    r.ask()
    assert r.s.state == "THINKING"


def test_always_on_keeps_words_out_of_the_log(always, capsys):
    r = always
    r.link.channel.receive(json.dumps(dict(type="done", session_id=r.turn, answer="Private answer")))
    r.whisper.feed(r.s, QUIET)
    out = capsys.readouterr().out
    assert r.s.state == "FOLLOW_UP" and "VENUS" in out and "Private" not in out
    r.ask()
    out = capsys.readouterr().out
    assert "WHISPER" in out and "secret" not in out


def test_always_on_needs_the_running_core(cli, monkeypatch):
    monkeypatch.setattr(session, "capture", lambda *a, **kw: pytest.fail("mic opened"))
    for flags in (["--always"], ["--always", "--gemini"], ["--always", "--venus", "--seconds", "5"]):
        with pytest.raises(SystemExit):
            cli(session, *flags)


def test_without_follow_up_talk_after_an_answer_is_ignored(always):
    r = always
    r.s.follow = 0
    r.link.channel.take()
    r.link.channel.receive(json.dumps(dict(type="done", session_id=r.turn, answer="Done.")))
    r.whisper.feed(r.s, QUIET)
    assert r.s.state == "IDLE"
    r.s.detector.feed.side_effect = lambda *_, **__: False
    for _ in range(2 * FRAMES_PER_SECOND):
        r.whisper.feed(r.s, LOUD)
    assert r.s.state == "IDLE" and r.s.completed == 1
    assert json.loads(r.link.channel.take())["type"] == "reset"  # The page shows it's waiting again.
    assert r.link.channel.take() is None


def test_timer_chimes_between_turns_and_stays_wakeable(make_session, monkeypatch):
    now, bells = [100.0], []
    monkeypatch.setattr("benchmark.handsfree.monotonic", lambda: now[0])

    def bell():
        bells.append(FakeSound())
        return bells[-1]

    wire = Channel()
    future = Future()
    whisper = HandsFree(lambda _: future, wire, bell=bell)
    s = make_session(follow_up_seconds=0)
    s.on_audio = whisper.submit
    s.detector.feed.side_effect = lambda _, armed: False
    whisper.feed(s, QUIET)
    assert not bells
    wire.receive('{"type":"ringing","on":true}')
    whisper.feed(s, QUIET)
    whisper.feed(s, QUIET)
    assert len(bells) == 1 and s.detector.feed.call_args.kwargs["armed"]
    bells[0].over = True
    whisper.feed(s, QUIET)
    assert len(bells) == 1
    now[0] += 4
    whisper.feed(s, QUIET)
    assert len(bells) == 2
    # A wake cuts the chime off, and it stays quiet for the whole turn.
    s.detector.feed.side_effect = lambda _, armed: armed
    whisper.feed(s, QUIET)
    assert s.state == "LISTENING" and bells[1].stopped
    now[0] += 4
    speak(s)
    turn = finish(s)
    whisper.feed(s, QUIET)
    future.set_result(("Stop.", 100, 0, 0))
    whisper.feed(s, QUIET)
    wire.receive('{"type":"ringing","on":false}')
    wire.receive(json.dumps(dict(type="done", session_id=turn, answer="Okay.")))
    s.detector.feed.side_effect = lambda _, armed: False
    for _ in range(5):
        whisper.feed(s, QUIET)
    assert s.state == "IDLE" and len(bells) == 2


def test_a_broken_speaker_does_not_stop_voice(make_session, capsys):
    wire = Channel()
    whisper = HandsFree(None, wire, bell=Mock(side_effect=FileNotFoundError))
    s = make_session()
    wire.receive('{"type":"ringing","on":true}')
    for _ in range(3):
        whisper.feed(s, QUIET)
    assert whisper.bell.call_count == 1 and "could not open the speaker" in capsys.readouterr().out
    wire.drop()
    assert not wire.ringing
