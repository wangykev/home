"""The echo test must restore the array and keep the two channels apart."""

from array import array
import subprocess
import sys
from unittest.mock import Mock
import wave

import pytest
import usb.core
import usb.util

import cancel

LEFT, RIGHT, DELAY = (35, 15), (35, 19), (35, 26)


@pytest.fixture
def rig(monkeypatch, tmp_path):
    dev = Mock(registers={(48, 0): bytes([2, 1, 1]), (33, 3): bytes([1, 0, 0, 0]), LEFT: bytes([9, 9]),
                          RIGHT: bytes([7, 3]), DELAY: bytes([12, 0, 0, 0])}, during=None, busy=2)

    def transfer(direction, request, command, resource, data, timeout):
        if direction == 0xC0:
            if dev.busy:
                dev.busy -= 1
                return bytes([64]) + bytes(data - 1)
            value = dev.registers[resource, command ^ 0x80]
            assert data == len(value) + 1
            return bytes(1) + value
        assert (resource, command) in (LEFT, RIGHT, DELAY)  # Never saves or touches anything else.
        dev.registers[resource, command] = bytes(data)
        return len(data)

    dev.ctrl_transfer.side_effect = transfer
    dev.player = Mock(**{"poll.return_value": None})
    dev.pcm = array("h", [1000, -50] * 1600).tobytes()

    def run(command, **_):
        assert command[0] == "arecord"
        dev.during = dict(dev.registers)
        if isinstance(dev.pcm, Exception):
            raise dev.pcm
        return Mock(stdout=dev.pcm)

    monkeypatch.setattr(usb.core, "find", Mock(return_value=[dev]))
    monkeypatch.setattr(usb.util, "dispose_resources", Mock())
    monkeypatch.setattr(cancel, "sleep", lambda _: None)
    monkeypatch.setattr(subprocess, "Popen", Mock(return_value=dev.player))
    monkeypatch.setattr(subprocess, "run", run)
    (tmp_path / "song.wav").write_bytes(b"x")

    def start(*more):
        monkeypatch.setattr(sys, "argv", ["cancel.py", str(tmp_path / "song.wav"), "--folder", str(tmp_path / "out"), *more])
        return cancel.main()

    dev.start, dev.out, dev.before = start, tmp_path / "out", dict(dev.registers)
    return dev


def test_records_both_sides_and_restores(rig, capsys):
    assert rig.start("--delay", "-32") == 0
    assert rig.during[LEFT] == bytes([8, 0]) and rig.during[RIGHT] == bytes([1, 0])
    assert rig.during[DELAY] == (-32).to_bytes(4, "little", signed=True)
    assert rig.registers == rig.before
    for name, sample in ("cleaned", 28000), ("raw", -28000):
        with wave.open(str(rig.out / f"{name}.wav")) as clip:
            assert (clip.getnchannels(), clip.getframerate(), clip.getnframes()) == (1, 16000, 1600)
            assert array("h", clip.readframes(1))[0] == sample
    said = capsys.readouterr().out
    assert "Firmware 2.1.1" in said and "Cancelling: working" in said and "restored" in said
    rig.player.terminate.assert_called_once()


def test_says_when_cancelling_fails(rig, capsys):
    rig.registers[33, 3] = bytes(4)
    assert rig.start() == 0
    assert rig.during[DELAY] == bytes([12, 0, 0, 0])
    assert "NOT working" in capsys.readouterr().out


@pytest.mark.parametrize("pcm", [KeyboardInterrupt(), subprocess.CalledProcessError(1, "arecord"), bytes(6400)])
def test_restores_after_trouble(rig, pcm):
    if isinstance(pcm, KeyboardInterrupt):
        cancel_run = subprocess.run

        def interrupted(command, **more):
            cancel_run(command, **more)
            raise KeyboardInterrupt
        subprocess.run = interrupted  # The fixture's monkeypatch puts the real one back.
        assert rig.start() == 130
    else:
        rig.pcm = pcm
        with pytest.raises(SystemExit):
            rig.start()
    assert rig.registers == rig.before
    rig.player.terminate.assert_called_once()


def test_short_music(rig, capsys):
    rig.player.poll.return_value = 0
    with pytest.raises(SystemExit):
        rig.start()
    assert "stopped early" in capsys.readouterr().err and rig.registers == rig.before
