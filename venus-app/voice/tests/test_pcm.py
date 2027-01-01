"""Deterministic PCM fixtures. No test opens a microphone."""

from contextlib import closing
from struct import pack
import sys

import pytest

import main
from main import CaptureBuffer, SAMPLES, WINDOW


def stereo(left, right):
    return pack("<hh", left, right) * SAMPLES


def test_synthetic_pcm_batch():
    # Include both signed limits and a sample with distinct high and low bytes.
    samples = (-32768, -1, 0, 0x1234, 32767) * 32
    window = WINDOW.pack(*samples)
    assert window[:10] == bytes.fromhex("00 80 ff ff 00 00 34 12 ff 7f")
    assert len(window) == 320
    assert len(window * 5) == 1600


@pytest.mark.parametrize("channel", ["left", "right"])
@pytest.mark.parametrize("read_size", [1, 639, 640, 641, 4096])
def test_order_and_channel_across_reads(channel, read_size):
    # 4096 bytes models a 1024-sample ALSA period, spanning 6.4 windows.
    pcm = b"".join(pack("<hh", i - 32768, 32767 - i) for i in range(1600))
    buffer = CaptureBuffer(channel)
    frames = []
    for offset in range(0, len(pcm), read_size):
        frames.extend(buffer.feed(pcm[offset:offset + read_size]))
    expected = [i - 32768 if channel == "left" else 32767 - i for i in range(1600)]
    assert [len(frame) for frame in frames] == [320] * 10
    assert b"".join(frames) == pack("<1600h", *expected) == buffer.snapshot()


def test_history_wrap_and_partial_sample():
    buffer = CaptureBuffer("left")
    assert buffer.snapshot() == b""
    for i in range(1000):
        frames = list(buffer.feed(stereo(i, -i)))
        assert frames == [pack("<h", i) * 160]
        assert len(buffer) == min(i + 1, 300)
    assert len(buffer.snapshot()) == 96_000
    assert buffer.snapshot() == b"".join(pack("<h", i) * 160 for i in range(700, 1000))
    assert list(buffer.feed(stereo(1, 2)[:-1])) == []
    buffer.reset()
    assert buffer.snapshot() == b""
    assert list(buffer.feed(stereo(-3, 9))) == [pack("<h", -3) * 160]


def test_reconnect_drops_stale_samples(monkeypatch):
    calls = []

    def source(device, samples, deadline):
        calls.append((device, samples))
        if len(calls) == 1:
            yield stereo(10, 20) + b"\xff"
        else:
            yield stereo(30, 40) * 99

    monkeypatch.setattr(main, "read_pcm", source)
    monkeypatch.setattr(main.time, "sleep", lambda _: None)
    buffer = CaptureBuffer("right")
    frames = list(main.capture(buffer, "fake", 1))
    assert calls == [("fake", 16000), ("fake", 15840)]
    assert frames == [pack("<h", 20) * 160] + [pack("<h", 40) * 160] * 99
    assert buffer.snapshot() == b"".join(frames[1:])


def test_disconnect_retries_are_bounded(monkeypatch):
    def disconnected(*args):
        yield b"\xff"

    delays = []
    monkeypatch.setattr(main, "read_pcm", disconnected)
    monkeypatch.setattr(main.time, "sleep", delays.append)
    with pytest.raises(RuntimeError, match="ended early"):
        list(main.capture(CaptureBuffer(), "fake", 1))
    assert len(delays) == 2


def test_capture_is_opt_in(monkeypatch, capsys):
    monkeypatch.setattr(main.subprocess, "Popen", lambda *a, **kw: pytest.fail("mic opened"))
    monkeypatch.setattr(sys, "argv", ["main.py"])
    assert main.main() == 0
    assert "mic disabled" in capsys.readouterr().out
    for duration in ("0", "61"):
        monkeypatch.setattr(sys, "argv", ["main.py", "--capture", duration])
        with pytest.raises(SystemExit):
            main.main()


def test_foreground_pipe_and_cleanup(monkeypatch, capsys):
    # Substitute a synthetic child while exercising the real pipe and cleanup.
    popen = main.subprocess.Popen
    children = []

    def fake_arecord(cmd, **kwargs):
        assert cmd[0] == "arecord" and "--fatal-errors" in cmd
        expected = {"-D": "fake", "-t": "raw", "-f": "S16_LE",
                    "-r": "16000", "-c": "2", "-s": "64000"}
        assert "--period-time=20000" in cmd and "--buffer-time=500000" in cmd
        assert {flag: cmd[cmd.index(flag) + 1] for flag in expected} == expected
        script = ("import sys, time; sys.stdout.buffer.write(b'\\x01\\x00\\x00\\x80'*64000); "
                  "sys.stdout.flush(); time.sleep(10)")
        child = popen([sys.executable, "-c", script], **kwargs)
        children.append(child)
        return child

    monkeypatch.setattr(main.subprocess, "Popen", fake_arecord)
    monkeypatch.setattr(sys, "argv", [
        "main.py", "--capture", "4", "--device", "fake", "--channel", "right",
    ])
    assert main.main() == 0
    output = capsys.readouterr().out
    assert "frames=400" in output and "peak=32768" in output
    assert "history cleared" in output
    assert len(children) == 1 and children[0].poll() is not None


def test_early_stop_closes_stream(monkeypatch):
    stopped = []

    def stream(*args):
        try:
            yield stereo(3, 4) * 10
        finally:
            stopped.append(True)

    monkeypatch.setattr(main, "read_pcm", stream)
    with closing(main.capture(CaptureBuffer(), "fake", 1)) as frames:
        next(frames)
    assert stopped == [True]


def test_endless_capture_forgives_old_interruptions(monkeypatch):
    commands, rounds = [], []

    class Child:
        def __init__(self, command, **_):
            commands.append(command)
            raise FileNotFoundError

    monkeypatch.setattr(main.subprocess, "Popen", Child)
    with pytest.raises(RuntimeError, match="arecord is missing"):
        next(main.capture(CaptureBuffer(), "fake", main.inf))
    assert "-s" not in commands[0]

    def flaky(*args):
        rounds.append(args)
        if len(rounds) <= 5:  # More interruptions than a timed capture allows.
            yield stereo(1, 2)

    monkeypatch.setattr(main, "read_pcm", flaky)
    monkeypatch.setattr(main.time, "sleep", lambda _: None)
    frames = []
    with pytest.raises(RuntimeError, match="ended early"):  # A mic that's really gone.
        for frame in main.capture(CaptureBuffer(), "fake", main.inf):
            frames.append(frame)
    assert len(frames) == 5 and len(rounds) == 7
