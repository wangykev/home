"""Turn decisions with scripted models. No mic, downloads or real inference."""

import base64
from pathlib import Path
import sys

import pytest

np = pytest.importorskip("numpy")
pytest.importorskip("onnxruntime")
sys.path.insert(0, str(Path(__file__).resolve().parent))

import compare  # noqa: E402
from detect import CHUNK, TurnDetector, features  # noqa: E402

LOUD = np.full(160, 8000, "<i2").tobytes()
QUIET = bytes(320)


class LevelVad:
    def reset(self):
        pass

    def __call__(self, chunk):
        return float(np.abs(chunk).max() > 0.1)


class Scores:
    def __init__(self, *scores):
        self.scores = list(scores)
        self.lengths = []

    def __call__(self, audio):
        self.lengths.append(len(audio))
        return self.scores.pop(0)


def drive(detector, *parts):
    """Return elapsed ms and state at the first READY."""
    elapsed = 0
    for frame, ms in parts:
        for _ in range(ms // 10):
            elapsed += 10
            if detector.step(frame) == "READY":
                return elapsed
    return None


def test_finished_thought_ends_soon_after_the_pause():
    detector = TurnDetector(LevelVad(), Scores(0.9))
    end = drive(detector, (LOUD, 1000), (QUIET, 2000))
    assert 1400 <= end <= 1470
    assert detector.reason == "finished"


def test_unfinished_thought_waits_and_is_checked_again():
    model = Scores(0.05, 0.9)
    detector = TurnDetector(LevelVad(), model)
    end = drive(detector, (LOUD, 1000), (QUIET, 1000), (LOUD, 1000), (QUIET, 2000))
    assert 3400 <= end <= 3470
    assert not model.scores


def test_carrying_on_after_a_finished_sentence_keeps_the_turn_open():
    detector = TurnDetector(LevelVad(), Scores(0.9, 0.9))
    end = drive(detector, (LOUD, 1000), (QUIET, 330), (LOUD, 1000), (QUIET, 1000))
    assert 2730 <= end <= 2800


def test_long_quiet_ends_even_when_unfinished():
    detector = TurnDetector(LevelVad(), Scores(0.05))
    end = drive(detector, (LOUD, 1000), (QUIET, 2000))
    assert 2500 <= end <= 2570
    assert detector.reason == "long pause"


def test_unsure_waits_less_than_unfinished():
    detector = TurnDetector(LevelVad(), Scores(0.3), unsure_ms=800)
    end = drive(detector, (LOUD, 1000), (QUIET, 2000))
    assert 1800 <= end <= 1870
    assert detector.reason == "unsure"


def test_quieter_voice_does_not_hold_the_turn_open():
    murmur = np.full(160, 1600, "<i2").tobytes()  # 14 dB below LOUD
    parts = (LOUD, 1000), (murmur, 1000)

    class Hears(LevelVad):
        def __call__(self, chunk):
            return float(np.abs(chunk).max() > 0.01)

    assert drive(TurnDetector(Hears(), Scores(), gate_db=None), *parts) is None
    # Soft at first, then background once nothing louder follows.
    detector = TurnDetector(Hears(), Scores(), gate_db=12)
    assert 1970 <= drive(detector, (LOUD, 1000), (murmur, 2000)) <= 2070
    assert detector.reason == "background voice"
    for _ in range(50):
        assert detector.step(murmur) == "READY"  # The TV can't cancel the reply.
    for _ in range(10):
        state = detector.step(LOUD)
    assert state == "SPEECH"
    assert drive(TurnDetector(Hears(), Scores(0.9), gate_db=12),
                 (LOUD, 500), (murmur, 800), (LOUD, 500)) is None


def test_short_gap_and_click_never_reach_the_model():
    detector = TurnDetector(LevelVad(), Scores())
    assert drive(detector, (LOUD, 30), (QUIET, 3000)) is None
    assert drive(detector, (LOUD, 500), (QUIET, 150), (LOUD, 500)) is None


def test_model_audio_is_bounded_to_eight_seconds():
    model = Scores(0.9)
    drive(TurnDetector(LevelVad(), model), (LOUD, 12000), (QUIET, 500))
    assert 8 * 16000 <= model.lengths[0] < 8 * 16000 + CHUNK


def test_commit_rearms():
    detector = TurnDetector(LevelVad(), Scores(0.9, 0.9))
    for _ in range(2):
        assert drive(detector, (LOUD, 1000), (QUIET, 1000))
        detector.commit()
        assert detector.state == "SILENCE" and not detector.audio


def test_carrying_on_after_ready_is_one_request():
    model = Scores(0.9, 0.9)
    detector = TurnDetector(LevelVad(), model)
    assert drive(detector, (LOUD, 1000), (QUIET, 1000))
    for _ in range(100):
        state = detector.step(LOUD)
    assert state == "SPEECH" and detector.resumed == 1
    assert drive(detector, (QUIET, 1000))
    assert model.lengths[1] > 2 * 16000  # Both halves reach the model.


def test_features_shape():
    assert features(np.zeros(1000)).shape == (80, 800)


def test_comparison_marks_a_cut_off_and_a_late_end(monkeypatch, capsys):
    monkeypatch.setattr(compare, "Silero", LevelVad)
    monkeypatch.setattr("meter.webrtcvad.Vad.is_speech", lambda _, frame, rate: frame == LOUD)
    config = compare.endpoint_settings(Path(compare.HERE.parent / "voice.example.yaml"))
    result = compare.Comparison(config, Scores(0.1, 0.9))
    frames = [LOUD] * 100 + [QUIET] * 100 + [LOUD] * 100 + [QUIET] * 300
    compare.turn(result, frames)
    old, new = compare.report(result)
    assert old < 0 < new < 1300
    assert "CUT OFF" in capsys.readouterr().out


def test_resuming_during_the_reply_wait_is_not_a_cut_off(monkeypatch):
    monkeypatch.setattr(compare, "Silero", LevelVad)
    config = compare.endpoint_settings(Path(compare.HERE.parent / "voice.example.yaml"))
    result = compare.Comparison(config, Scores(0.9, 0.9), 800)
    compare.turn(result, [LOUD] * 100 + [QUIET] * 80 + [LOUD] * 100 + [QUIET] * 400)
    assert result.resumed == 1
    assert 1150 <= result.delays()[1] <= 1300


def test_background_voice_without_a_pause_still_gets_a_reply(monkeypatch):
    class Hears(LevelVad):
        def __call__(self, chunk):
            return float(np.abs(chunk).max() > 0.01)

    monkeypatch.setattr(compare, "Silero", Hears)
    config = compare.endpoint_settings(Path(compare.HERE.parent / "voice.example.yaml"))
    result = compare.Comparison(config, Scores(), 800)
    murmur = np.full(160, 1600, "<i2").tobytes()
    compare.turn(result, [LOUD] * 100 + [murmur] * 500)
    assert result.reason == "background voice"
    assert 0 < result.delays()[1] < 2000


def test_wav_format_is_checked(tmp_path):
    import wave
    path = tmp_path / "bad.wav"
    with wave.open(str(path), "wb") as clip:
        clip.setnchannels(2)
        clip.setsampwidth(2)
        clip.setframerate(44100)
        clip.writeframes(bytes(400))
    with pytest.raises(ValueError):
        compare.read_wav(path)


def loopback(script):
    """A fake Google. script(link) runs after setup is accepted."""
    from threading import Thread
    from websockets.sync.server import serve

    def handle(link):
        link.recv()
        link.send('{"setupComplete":{}}')
        script(link)

    server = serve(handle, "127.0.0.1", 0)
    Thread(target=server.serve_forever, daemon=True).start()
    return server, f"ws://127.0.0.1:{server.socket.getsockname()[1]}"


def test_google_text_and_when_it_settled():
    import json
    import time

    def script(link):
        total = 0
        while True:
            sent = json.loads(link.recv())["realtimeInput"]
            if sent.get("audioStreamEnd"):
                break
            total += len(base64.b64decode(sent["audio"]["data"]))
        assert total == 3200 + 320  # The short tail arrives too.
        for kind, text in (("interimInputTranscription", "Volume"),
                           ("interimInputTranscription", "volume down"),
                           ("inputTranscription", "Volume down.")):
            link.send(json.dumps({"serverContent": {kind: {"text": text}}}))
            time.sleep(0.1)
        for _ in link:
            pass

    server, url = loopback(script)
    try:
        google = compare.Google("secret", url)
        for _ in range(11):
            google.feed(QUIET)
        assert google.finish() == "Volume down."
        assert google.error is None
        assert google.settled() == google.history[1][0]  # Punctuation isn't a change.
    finally:
        server.shutdown()


def test_google_failure_is_reported_without_the_key():
    server, url = loopback(lambda link: link.close(1008, "bad key secret"))
    try:
        google = compare.Google("secret", url)
        google.finish()
        assert google.error and "secret" not in google.error
    finally:
        server.shutdown()
    refused = compare.Google("secret", "ws://127.0.0.1:1")
    assert refused.error and refused.finish() == ""


def test_guided_run_scores_and_redoes(monkeypatch, capsys):
    monkeypatch.setattr(compare, "Silero", LevelVad)
    monkeypatch.setattr(compare, "whisper", lambda worker, pcm: ("Volume down!", 300))
    config = compare.endpoint_settings(Path(compare.HERE.parent / "voice.example.yaml"))
    answers = iter(["", "r", "", ""])
    monkeypatch.setattr("builtins.input", lambda _: next(answers))
    compare.live(lambda: compare.Comparison(config, Scores(0.9)),
                 lambda: (f for f in [LOUD] * 100 + [QUIET] * 400), False,
                 worker=object(), phrases=("Volume … down", "Volume up"))
    out = capsys.readouterr().out
    assert "2 turns" in out and "1/2 exactly right" in out


def test_respeaker_uses_the_configured_channel_and_stops_the_mic(monkeypatch):
    import main
    closed = []

    def read_pcm(device, samples, deadline):
        try:
            while True:
                yield np.tile(np.array([1, 2], "<i2"), 160).tobytes()
        finally:
            closed.append(device)

    monkeypatch.setattr(main, "read_pcm", read_pcm)
    frames = compare.respeaker({"device": "fake", "channel": "right"})
    assert set(np.frombuffer(next(frames), "<i2")) == {2}
    frames.close()
    assert closed == ["fake"]


def test_a_mic_dropout_retries_the_same_phrase(monkeypatch, capsys):
    monkeypatch.setattr(compare, "Silero", LevelVad)
    config = compare.endpoint_settings(Path(compare.HERE.parent / "voice.example.yaml"))

    def broken():
        yield LOUD
        raise RuntimeError("The mic dropped out")

    takes = iter([broken(), (f for f in [LOUD] * 100 + [QUIET] * 400)])
    monkeypatch.setattr("builtins.input", lambda _: "")
    compare.live(lambda: compare.Comparison(config, Scores(0.9)), lambda: next(takes), False,
                 phrases=("Volume down",))
    out = capsys.readouterr().out
    assert out.count("1/1   Volume down") == 2 and "doesn't count" in out
