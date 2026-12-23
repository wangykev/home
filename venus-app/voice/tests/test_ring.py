"""Exercise USB requests and cleanup without an array, microphone or wake model."""

import sys
from threading import Event
from unittest.mock import Mock

import pytest
import usb.core
import usb.util

import ring
import session
from voice_config import HERE, settings

EXAMPLE = HERE / "voice.example.yaml"
CONFIG = settings(EXAMPLE)["ring"]
ORIGINAL = [(16, bytes.fromhex("56341200")), (12, b"\x04")]


@pytest.fixture
def array(monkeypatch):
    dev = Mock()
    dev.writes = []
    registers = dict(ORIGINAL)

    def transfer(direction, request, command, resource, data, timeout):
        assert request == 0 and resource == 20 and 0 < timeout <= 500
        if direction == 0xC0:
            assert (command, data) in [(0x8C, 2), (0x90, 5)]
            return b"\x00" + registers[command & 0x7f]
        assert direction == 0x40 and (command, len(data)) in [(12, 1), (16, 4)]
        dev.writes.append((command, data))
        registers[command] = data
        return len(data)

    dev.ctrl_transfer.side_effect = transfer
    monkeypatch.setattr(usb.core, "find", Mock(return_value=[dev]))
    monkeypatch.setattr(usb.util, "dispose_resources", Mock())
    monkeypatch.setattr(ring, "sleep", lambda _: None)
    return dev


def test_probe_only_reads(array, monkeypatch, capsys):
    monkeypatch.setattr(sys, "argv", ["ring.py", "--probe"])
    assert ring.main() == 0
    assert "effect=4 (direction) color=#123456" in capsys.readouterr().out
    usb.core.find.assert_called_once_with(find_all=True, idVendor=0x2886, idProduct=0x001A)
    usb.util.dispose_resources.assert_called_once_with(array)
    assert not array.writes


@pytest.mark.parametrize("count", [0, 2])
def test_require_one_array(array, count):
    usb.core.find.return_value = [array] * count
    with pytest.raises(RuntimeError, match="Expected one"), ring.session_ring(CONFIG):
        pytest.fail("started without unique device")
    array.ctrl_transfer.assert_not_called()


def test_demo_colors_and_restore(array, monkeypatch):
    now = 0.0

    def advance(seconds):
        nonlocal now
        now += seconds

    monkeypatch.setattr(ring, "monotonic", lambda: now)
    monkeypatch.setattr(ring, "sleep", advance)
    monkeypatch.setattr(sys, "argv", ["ring.py", "--demo", "--config", str(EXAMPLE)])
    assert ring.main() == 0
    assert array.writes[0] == (12, b"\x00")
    assert array.writes[1] == (16, bytes.fromhex("ff842600"))
    assert now == pytest.approx(16)
    assert [v[0] for cmd, v in array.writes[:-2] if cmd == 12] == [0, 3]
    assert 150 < len(array.writes) < 225
    assert array.writes[-2:] == ORIGINAL


def test_smooth_cycle_has_no_blackout_or_restart(array, monkeypatch):
    leds = ring.Ring(array, dict(CONFIG, breath_ms=1500, breath_min_percent=20))
    levels = []
    monkeypatch.setattr(ring, "monotonic", lambda: frame / 50)
    for frame in range(76):
        assert leds.render("thinking") == pytest.approx(0.02)
        levels.append(max(leds.rgb))
    assert levels[0] == levels[-1] == 247
    assert min(levels) == 49
    assert levels[:38] == sorted(levels[:38], reverse=True)
    assert levels[38:] == sorted(levels[38:])
    assert max(abs(a - b) for a, b in zip(levels, levels[1:])) <= 9
    assert [v for cmd, v in array.writes if cmd == 12] == [b"\x03"]


def test_speaking_keeps_phase_and_blends_then_stops(array, monkeypatch):
    leds = ring.Ring(array, dict(CONFIG, breath_ms=1500, breath_min_percent=20))
    now = 0
    monkeypatch.setattr(ring, "monotonic", lambda: now)
    leds.render("thinking")
    now = 0.5
    leds.render("thinking")
    before = leds.rgb
    leds.render("speaking")
    assert leds.rgb == before
    now = 0.575
    leds.render("speaking")
    assert leds.rgb[0] < before[0] and leds.rgb[1] > before[1]
    now = 0.75
    leds.render("speaking")
    assert leds.rgb == bytes([7, 39, 19])
    now = 1.5
    leds.render("speaking")
    assert leds.rgb == bytes.fromhex("22C55E")
    leds.render("follow_up")
    now += 0.2
    assert leds.render("follow_up") is None
    assert leds.rgb == bytes.fromhex("38BDF8")
    leds.render("thinking")
    assert leds.render("idle") is None
    assert array.writes[-1] == (12, b"\x00")


def test_custom_pace_floor_and_black(array, monkeypatch):
    colors = dict(CONFIG["colors"], speaking="#000000")
    leds = ring.Ring(array, dict(CONFIG, breath_ms=3000, breath_min_percent=40, colors=colors))
    now = 0
    monkeypatch.setattr(ring, "monotonic", lambda: now)
    leds.render("thinking")
    now = 1.5
    leds.render("thinking")
    assert leds.rgb == bytes([67, 34, 99])
    assert leds.render("speaking") is None
    assert leds.effect == ring.OFF


def test_interrupted_demo_restores_both_registers(array, monkeypatch):
    monkeypatch.setattr(sys, "argv", ["ring.py", "--demo", "--config", str(EXAMPLE)])
    monkeypatch.setattr(ring, "sleep", Mock(side_effect=KeyboardInterrupt))
    assert ring.main() == 130
    assert array.writes == [(12, b"\x00"), *ORIGINAL]
    usb.util.dispose_resources.assert_called_once_with(array)


@pytest.mark.parametrize("bad", [b"", b"\x00", b"\x03" + bytes(4), PermissionError()])
def test_failed_snapshot_prevents_writes(array, bad):
    array.ctrl_transfer.side_effect = [b"\x00\x04", bad]
    with pytest.raises((RuntimeError, OSError)), ring.session_ring(CONFIG):
        pytest.fail("started after failed snapshot")
    assert array.ctrl_transfer.call_count == 2
    usb.util.dispose_resources.assert_called_once_with(array)


def test_busy_retry_and_limits(array):
    array.ctrl_transfer.side_effect = [b"@", b"\x00\x04"] + [b"@"] * 5
    assert ring.read(array, 12, 1) == 4
    with pytest.raises(RuntimeError, match="busy"):
        ring.read(array, 12, 1)


def test_incomplete_write_restores_before_capture(array):
    saved = [b"\x00\x04", b"\x00\x56\x34\x12\x00"]
    array.ctrl_transfer.side_effect = [*saved, 0, 4, 1, *saved]
    with pytest.raises(RuntimeError, match="Incomplete"), ring.session_ring(CONFIG):
        pytest.fail("started despite failed write")
    assert [(c.args[2], c.args[4]) for c in array.ctrl_transfer.call_args_list[-4:-2]] == ORIGINAL


def test_permission_hint_identifies_the_device(array):
    array.bus, array.address = 1, 7
    array.ctrl_transfer.side_effect = usb.core.USBError("access denied", error_code=-3)
    with pytest.raises(RuntimeError, match="/dev/bus/usb/001/007"), ring.session_ring(CONFIG):
        pytest.fail("started despite failed USB access")
    assert not array.writes


def test_unknown_effect_left_untouched(array):
    array.ctrl_transfer.side_effect = [b"\x00\x06", bytes(5)]
    with pytest.raises(RuntimeError, match="Unknown LED effect"), ring.control(array):
        pytest.fail("unexpected firmware")
    assert array.ctrl_transfer.call_count == 2


def test_demo_detects_ignored_writes(array, monkeypatch, capsys):
    monkeypatch.setattr(sys, "argv", ["ring.py", "--demo", "--config", str(EXAMPLE)])
    # Simulate firmware acknowledging USB transfers but keeping the original effect.
    saved = [b"\x00\x04", b"\x00\x56\x34\x12\x00"]
    array.ctrl_transfer.side_effect = [*saved, 1, *saved, 4, 1, *saved]
    with pytest.raises(SystemExit):
        ring.main()
    assert "readback mismatch for idle" in capsys.readouterr().err
    assert array.ctrl_transfer.call_count == 9


def test_failed_restore_is_reported_and_device_is_released(array):
    array.ctrl_transfer.side_effect = [b"\x00\x04", bytes(5), 4, 1, bytes(2), bytes(5)]
    with pytest.raises(RuntimeError, match="restoration"), ring.device() as dev, ring.control(dev):
        pass
    usb.util.dispose_resources.assert_called_once_with(array)


def test_live_ring_drives_custom_color_then_restores_on_interrupt(array, monkeypatch):
    illuminated = Event()
    transfer = array.ctrl_transfer.side_effect

    def observe(*args):
        result = transfer(*args)
        if array.writes and array.writes[-1] == (12, b"\x03"):
            illuminated.set()
        return result

    array.ctrl_transfer.side_effect = observe
    detector = Mock(wakes=1, gaps=0)
    detector.feed.return_value = True

    def source(buffer, device, seconds, *, on_gap):
        assert array.writes == [(12, b"\x00")]
        yield from buffer.feed(bytes(640))
        assert illuminated.wait(2)
        raise KeyboardInterrupt

    monkeypatch.setattr(session, "capture", source)
    config = settings(EXAMPLE)
    config["ring"]["colors"]["listening"] = "#AB12CD"
    with ring.session_ring(config["ring"]) as show:
        assert session.run(config, detector, 1, show) == 130
    assert array.writes[1:3] == [(16, bytes.fromhex("cd12ab00")), (12, b"\x03")]
    assert array.writes[-2:] == ORIGINAL
    usb.util.dispose_resources.assert_called_once_with(array)


def test_worker_animates_without_more_session_events_and_can_stop(array):
    dimmed, off = Event(), Event()
    transfer = array.ctrl_transfer.side_effect

    def observe(*args):
        result = transfer(*args)
        if args[0] == 0x40:
            if args[2] == 16 and args[4][2] < 168:
                dimmed.set()
            if args[2] == 12 and args[4] == bytes(1) and dimmed.is_set():
                off.set()
        return result

    array.ctrl_transfer.side_effect = observe
    with ring.session_ring(CONFIG) as show:
        show("thinking")
        assert dimmed.wait(2)
        show("idle")
        assert off.wait(2)
    assert array.writes[-3:] == [(12, bytes(1)), *ORIGINAL]


def test_slow_usb_keeps_only_latest_pending_state(array, monkeypatch):
    started, release, done = Event(), Event(), Event()
    seen = []

    def slow(self, state):
        seen.append(state)
        if state == "listening":
            started.set()
            assert release.wait(2)
        if state == "follow_up":
            done.set()

    monkeypatch.setattr(ring.Ring, "render", slow)
    with ring.session_ring(CONFIG) as show:
        show("listening")
        assert started.wait(2)
        for state in ("capturing", "thinking", "speaking", "follow_up"):
            show(state)
        release.set()
        assert done.wait(2)
    assert seen == ["idle", "listening", "follow_up"]
    assert array.writes == ORIGINAL


def test_usb_failure_does_not_cancel_session(array, monkeypatch, capsys):
    failed = Event()

    def broken(self, state):
        if state != "idle":
            failed.set()
            raise OSError("disconnected")

    monkeypatch.setattr(ring.Ring, "render", broken)
    with ring.session_ring(CONFIG) as show:
        show("listening")
        assert failed.wait(2)
        show("capturing")
    assert "terminal only" in capsys.readouterr().err
    assert array.writes == ORIGINAL


def test_usb_requires_explicit_timed_session(array, monkeypatch):
    monkeypatch.setattr(session, "load_model", Mock(return_value=Mock()))
    monkeypatch.setattr(session, "Detector", Mock(return_value=Mock(threshold=0.95)))
    monkeypatch.setattr(session, "run", Mock(return_value=0))
    args = ["session.py", "--config", str(EXAMPLE)]
    for flags in (["--check-config"], ["--seconds", "1"]):
        monkeypatch.setattr(sys, "argv", args + flags)
        assert session.main() == 0
    monkeypatch.setattr(sys, "argv", args + ["--check-config", "--ring"])
    with pytest.raises(SystemExit):
        session.main()
    usb.core.find.assert_not_called()
    monkeypatch.setattr(sys, "argv", args + ["--seconds", "1", "--ring"])
    assert session.main() == 0
    assert callable(session.run.call_args.args[-1])
    assert array.writes[-2:] == ORIGINAL
