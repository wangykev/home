"""Test visible ring behavior and safe restoration with an in-memory USB device."""

from threading import Event
from unittest.mock import Mock

import pytest
import usb.core
import usb.util

import ring
import session
from main import STEREO

# These are the firmware's effect and color registers, independent of Voice settings.
EFFECT, COLOR = 12, 16
ORIGINAL = {EFFECT: bytes([4]), COLOR: bytes.fromhex("56341200")}


@pytest.fixture
def array(monkeypatch):
    dev = Mock(registers=ORIGINAL.copy(), writes=[])

    def transfer(direction, request, command, resource, data, timeout):
        assert request == 0 and resource == 20 and 0 < timeout <= 500
        if direction == 0xC0:
            value = dev.registers[command ^ 0x80]
            assert data == len(value) + 1
            return bytes(1) + value
        assert direction == 0x40 and len(data) == len(ORIGINAL[command])
        dev.writes.append((command, data))
        dev.registers[command] = data
        dev.on_write(command, data)
        return len(data)

    dev.ctrl_transfer.side_effect = transfer
    monkeypatch.setattr(usb.core, "find", Mock(return_value=[dev]))
    monkeypatch.setattr(usb.util, "dispose_resources", Mock())
    monkeypatch.setattr(ring, "sleep", lambda _: None)
    return dev


@pytest.fixture
def palette(config):
    return config["ring"]


@pytest.fixture
def clock(monkeypatch):
    now = 0.0

    def advance(seconds):
        nonlocal now
        now += seconds

    monkeypatch.setattr(ring, "monotonic", lambda: now)
    monkeypatch.setattr(ring, "sleep", advance)
    return advance


def test_probe_only_reads(array, cli, capsys):
    assert cli(ring, "--probe") == 0
    assert "#123456" in capsys.readouterr().out
    usb.core.find.assert_called_once_with(find_all=True, idVendor=0x2886, idProduct=0x001A)
    usb.util.dispose_resources.assert_called_once_with(array)
    assert not array.writes


@pytest.mark.parametrize("count", [0, 2])
def test_require_one_array(array, count, palette):
    usb.core.find.return_value = [array] * count
    with pytest.raises(RuntimeError, match="Expected one"), ring.session_ring(palette):
        pytest.fail("started without unique device")
    array.ctrl_transfer.assert_not_called()


def test_demo_drives_colors_and_restores(array, clock, cli, palette):
    assert cli(ring, "--demo") == 0
    for state in ("listening", "capturing", "follow_up", "muted", "error"):
        rgb = int(palette["colors"][state][1:], 16)
        assert (COLOR, rgb.to_bytes(4, "little")) in array.writes
    assert array.registers == ORIGINAL


@pytest.mark.parametrize("period,floor", [(1000, 60), (1500, 20), (3000, 40)])
def test_breath_dims_and_recovers_without_blackout(array, palette, clock, period, floor):
    palette.update(breath_ms=period, breath_min_percent=floor)
    leds = ring.Ring(array, palette)
    levels = []
    # Sample equal fractions of a cycle, independent of the worker refresh rate.
    for _ in range(41):
        assert leds.render("thinking") > 0
        levels.append(max(leds.rgb))
        clock(period / 1000 / 40)
    peak = max(bytes.fromhex(palette["colors"]["thinking"][1:]))
    assert levels[0] == levels[-1] == peak
    assert levels[20] == pytest.approx(peak * floor / 100, abs=1)
    assert levels[:21] == sorted(levels[:21], reverse=True)
    assert levels[20:] == sorted(levels[20:])
    jumps = [abs(a - b) for a, b in zip(levels, levels[1:])]
    assert min(levels) > 0 and max(jumps) < (peak - min(levels)) / 4
    assert [value for cmd, value in array.writes if cmd == EFFECT] == [bytes([ring.SOLID])]


def test_phase_survives_color_change(array, palette, clock):
    leds = ring.Ring(array, palette)
    quarter = palette["breath_ms"] / 4000
    leds.render("thinking")
    clock(quarter)
    leds.render("thinking")
    before = leds.rgb
    leds.render("speaking")
    assert leds.rgb == before
    clock(quarter)
    leds.render("speaking")
    color = bytes.fromhex(palette["colors"]["speaking"][1:])
    assert leds.rgb == bytes(round(c * palette["breath_min_percent"] / 100) for c in color)
    clock(2 * quarter)
    leds.render("speaking")
    assert leds.rgb == color
    leds.render("follow_up")
    clock(quarter)
    assert leds.render("follow_up") is None


def test_steady_and_off_do_not_schedule_updates(array, palette):
    palette["breath_min_percent"] = 100
    palette["colors"]["speaking"] = "#000000"
    leds = ring.Ring(array, palette)
    assert leds.render("thinking") is None and leds.effect == ring.SOLID
    assert leds.render("speaking") is None and leds.effect == ring.OFF


def test_interrupted_demo_restores(array, monkeypatch, cli):
    monkeypatch.setattr(ring, "sleep", Mock(side_effect=KeyboardInterrupt))
    assert cli(ring, "--demo") == 130
    assert array.registers == ORIGINAL
    usb.util.dispose_resources.assert_called_once_with(array)


@pytest.mark.parametrize("bad", [b"", bytes(1), bytes([3]) + bytes(4), PermissionError()])
def test_failed_snapshot_prevents_writes(array, bad, palette):
    array.ctrl_transfer.side_effect = [bytes([0, 4]), bad]
    with pytest.raises((RuntimeError, OSError)), ring.session_ring(palette):
        pytest.fail("started after failed snapshot")
    assert all(c.args[0] == 0xC0 for c in array.ctrl_transfer.call_args_list)
    usb.util.dispose_resources.assert_called_once_with(array)


def test_busy_retry_and_limit(array):
    busy = bytes([64])
    array.ctrl_transfer.side_effect = [busy, bytes([0, 4])] + [busy] * 10
    assert ring.read(array, EFFECT, 1) == 4
    with pytest.raises(RuntimeError, match="busy"):
        ring.read(array, EFFECT, 1)


def test_short_write_restores_before_capture(array, palette):
    transfer = array.ctrl_transfer.side_effect

    def first_write_short(*args):
        result = transfer(*args)
        if args[0] == 0x40:
            array.ctrl_transfer.side_effect = transfer
            return 0
        return result

    array.ctrl_transfer.side_effect = first_write_short
    with pytest.raises(RuntimeError, match="Incomplete"), ring.session_ring(palette):
        pytest.fail("started despite failed write")
    assert array.registers == ORIGINAL


def test_permission_hint_identifies_device(array, palette):
    array.bus, array.address = 1, 7
    array.ctrl_transfer.side_effect = usb.core.USBError("access denied", error_code=-3)
    with pytest.raises(RuntimeError, match="/dev/bus/usb/001/007"), ring.session_ring(palette):
        pytest.fail("started despite failed USB access")
    assert not array.writes


def test_unknown_effect_left_untouched(array):
    array.registers[EFFECT] = bytes([255])
    with pytest.raises(RuntimeError, match="Unknown LED effect"), ring.control(array):
        pytest.fail("unexpected firmware")
    assert not array.writes


def test_demo_detects_ignored_writes(array, cli, capsys):
    array.on_write.side_effect = lambda *_: array.registers.update(ORIGINAL)
    with pytest.raises(SystemExit):
        cli(ring, "--demo")
    assert "readback mismatch" in capsys.readouterr().err


def test_failed_restore_reported_and_device_released(array):
    with pytest.raises(RuntimeError, match="restoration"), ring.device() as dev, ring.control(dev):
        array.on_write.side_effect = lambda *_: array.registers.update({EFFECT: bytes(1)})
    usb.util.dispose_resources.assert_called_once_with(array)


def test_live_wake_color_and_interrupt(array, config, monkeypatch):
    illuminated = Event()
    expected = int(config["ring"]["colors"]["listening"][1:], 16).to_bytes(4, "little")

    def observe(cmd, data):
        if cmd == COLOR and data == expected:
            illuminated.set()

    def source(buffer, *args, **kwargs):
        yield from buffer.feed(bytes(STEREO.size))
        assert illuminated.wait(2)
        raise KeyboardInterrupt

    array.on_write.side_effect = observe
    monkeypatch.setattr(session, "capture", source)
    detector = Mock(wakes=1, gaps=0)
    detector.feed.return_value = True
    with ring.session_ring(config["ring"]) as show:
        assert session.run(config, detector, 1, show) == 130
    assert array.registers == ORIGINAL


def test_worker_animates_until_idle(array, palette):
    changed, off = Event(), Event()
    colors = set()

    def observe(cmd, data):
        if cmd == COLOR:
            colors.add(data)
            if len(colors) > 1:
                changed.set()
        elif data == bytes([ring.OFF]) and changed.is_set():
            off.set()

    array.on_write.side_effect = observe
    with ring.session_ring(palette) as show:
        show("thinking")
        assert changed.wait(2)
        show("idle")
        assert off.wait(2)
    assert array.registers == ORIGINAL


def test_slow_usb_keeps_only_latest_pending_state(array, palette, monkeypatch):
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
    with ring.session_ring(palette) as show:
        show("listening")
        assert started.wait(2)
        for state in ("capturing", "thinking", "speaking", "follow_up"):
            show(state)
        release.set()
        assert done.wait(2)
    assert seen == ["idle", "listening", "follow_up"]


def test_usb_failure_leaves_session_running(array, palette, capsys):
    failed = Event()

    def fail_once(cmd, data):
        if cmd == COLOR and not failed.is_set():
            failed.set()
            raise OSError("disconnected")

    array.on_write.side_effect = fail_once
    with ring.session_ring(palette) as show:
        show("listening")
        assert failed.wait(2)
        show("capturing")
    assert "terminal only" in capsys.readouterr().err
    assert array.registers == ORIGINAL


def test_ring_requires_explicit_timed_session(array, cli, monkeypatch):
    monkeypatch.setattr(session, "load_model", Mock(return_value=Mock()))
    monkeypatch.setattr(session, "Detector", Mock(return_value=Mock(threshold=.5)))
    monkeypatch.setattr(session, "run", Mock(return_value=0))
    assert cli(session, "--check-config") == 0
    assert cli(session, "--seconds", "1") == 0
    with pytest.raises(SystemExit):
        cli(session, "--check-config", "--ring")
    usb.core.find.assert_not_called()
    assert cli(session, "--seconds", "1", "--ring") == 0
    assert callable(session.run.call_args.args[-1])
    assert array.registers == ORIGINAL
