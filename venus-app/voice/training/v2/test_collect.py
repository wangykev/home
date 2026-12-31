"""Synthetic stereo only. Never call ALSA or touch a real training folder."""

import json
from struct import pack
import sys
import wave

import pytest

from training.v2 import collect as c


@pytest.fixture
def data(tmp_path, monkeypatch):
    folder = tmp_path / "data"
    monkeypatch.setattr(c, "DATA", folder)
    monkeypatch.setattr(c, "read_pcm", lambda *_: pytest.fail("unexpected microphone access"))
    return folder


def run(monkeypatch, args, answers=()):
    keys = iter(answers)
    monkeypatch.setattr("builtins.input", lambda _: next(keys))
    monkeypatch.setattr(sys, "argv", ["collect", *args])
    return c.main()


def synthetic(device, count, deadline):
    raw = pack("<hh", 1500, -350) * count
    yield raw[:1]
    yield raw[1:]


def legacy(data, split, category, n, **extra):
    label, text = c.prompt(category, n)
    meta = dict(label=label, split=split, category=category, take=n, prompt=text,
                channels={}, room="desk", session="abc12345abcdef", saved_utc="12:00", **extra)
    c.save(data / split / category, n, bytes(640), meta)
    return data / split / category / f"{n:03}" / "metadata.json"


def test_backfill_preview_and_resume_via_staging_link(data, tmp_path, monkeypatch, capsys):
    spoken = [legacy(data, split, cat, 1) for split in c.SPLITS for cat in ("far", "confusers")]
    spoken.append(legacy(data, "train", "command", 2, speaker=None))
    untouched = [legacy(data, "train", "near", 14), legacy(data, "test", "near", 1),
                 legacy(data, "train", "noise-conversation", 1),
                 legacy(data, "train", "normal", 3, speaker="guest")]
    original = {p: p.read_bytes() for p in spoken + untouched}
    audio = {p: p.stat().st_mtime_ns for p in data.rglob("audio.wav")}
    link = tmp_path / "new-copy"
    link.symlink_to(data, target_is_directory=True)
    monkeypatch.setattr(c, "DATA", link)
    args = ["--backfill", "--speaker", "Resident1"]
    run(monkeypatch, args, [""])
    assert all(p.read_bytes() == raw for p, raw in original.items())
    assert "Skipping near" in capsys.readouterr().out
    run(monkeypatch, args, ["APPLY"])
    run(monkeypatch, args)
    for p in spoken:
        assert json.loads(p.read_bytes()) == dict(json.loads(original[p]), speaker="resident1")
        assert p.stat().st_mode & 0o077 == 0
    assert all(p.read_bytes() == original[p] for p in untouched)
    assert audio == {p: p.stat().st_mtime_ns for p in data.rglob("audio.wav")}


def test_exact_speaker_ranges_and_corrections(data, monkeypatch, capsys):
    paths = [legacy(data, "train", "near", n) for n in range(12, 16)]
    other = legacy(data, "validation", "near", 1)
    run(monkeypatch, ["--tag", "near", "12-13", "15", "--speaker", "resident1"], ["APPLY"])
    run(monkeypatch, ["--tag", "near", "15", "--speaker", "guest"], ["APPLY"])
    assert [json.loads(p.read_bytes()).get("speaker") for p in paths + [other]] == [
        "resident1", "resident1", None, "guest", None]
    capsys.readouterr()
    run(monkeypatch, ["--list", "near"])
    out = capsys.readouterr().out
    assert "speaker=guest" in out and "speaker=unassigned" in out and "session=abc12345" in out


def test_tag_preflight_and_write_failure(data, monkeypatch):
    first = legacy(data, "train", "near", 1)
    original = first.read_bytes()
    second = legacy(data, "train", "near", 2)
    second.write_text("{}")
    (second.parent.parent / "003").symlink_to(first.parent)
    for items in ([], ["0"], ["1-2"], ["1", "3"], ["1", "4"], ["2-1"], ["1-9999999"]):
        with pytest.raises(SystemExit):
            run(monkeypatch, ["--speaker", "guest", "--tag", "near", *items])
    for args in (["--tag", "near", "1"], ["--backfill"], ["--speaker", "../x"],
                 ["--tag", "noise-room", "1", "--speaker", "guest"]):
        with pytest.raises(SystemExit):
            run(monkeypatch, args)

    def fail(*args, **kwargs):
        raise OSError("disk full")

    monkeypatch.setattr(c.json, "dump", fail)
    with pytest.raises(SystemExit):
        run(monkeypatch, ["--tag", "near", "1", "--speaker", "guest"], ["APPLY"])
    assert first.read_bytes() == original


def test_speaker_menu_and_new_recordings(data, monkeypatch):
    monkeypatch.setattr(c, "read_pcm", synthetic)
    run(monkeypatch, ["--menu"], ["p", "Resident1", "near", "desk", "", "s", "q"])
    run(monkeypatch, ["--record", "near"], ["", "s"])
    run(monkeypatch, ["--record", "confusers", "--speaker", "guest"], ["", "s"])
    run(monkeypatch, ["--record", "noise-room", "--speaker", "guest", "--seconds", "1"], ["", "s"])
    for take, expected in [("near/001", "resident1"), ("near/002", None),
                           ("confusers/001", "guest"), ("noise-room/001", None)]:
        assert json.loads((data / "train" / take / "metadata.json").read_bytes())["speaker"] == expected


def test_plan_and_status(data, monkeypatch, capsys):
    for counts, _ in c.POSITIVES.values():
        assert len(counts) == len(c.SPLITS) and all(n > 0 for n in counts)
    assert c.prompt("command", 1)[1].startswith("Hey Venus, ")
    label, phrase = c.prompt("confusers", 1)
    assert label == "negative" and "hey venus" not in phrase.lower()
    assert run(monkeypatch, []) == 0
    assert "Mic disabled" in capsys.readouterr().out
    assert run(monkeypatch, ["--record", "near"], ["q"]) == 0
    assert not data.exists()


def test_resume_in_another_room_and_copy(data, tmp_path, monkeypatch):
    monkeypatch.setattr(c, "read_pcm", synthetic)
    args = ["--record", "near", "--seconds", "1"]
    assert run(monkeypatch, args + ["--room", "desk"], ["", "s"]) == 0
    first = data / "train/near/001"
    one = json.loads((first / "metadata.json").read_text())
    assert one["room"] == "desk" and one["label"] == "positive"
    with wave.open(str(first / "audio.wav")) as audio:
        assert (audio.getnchannels(), audio.getframerate(), audio.getsampwidth()) == (2, 16000, 2)
        samples = audio.getframerate()
        assert audio.getnframes() == samples
        assert audio.readframes(samples) == pack("<hh", 1500, -350) * samples
    for path in (data, first, first / "audio.wav", first / "metadata.json"):
        assert path.stat().st_mode & 0o077 == 0

    # New code folder after a move or reboot. Data and take numbers survive.
    link = tmp_path / "new-copy"
    link.symlink_to(data, target_is_directory=True)
    monkeypatch.setattr(c, "DATA", link)
    assert run(monkeypatch, ["--record", "far"], ["", "s"]) == 0
    assert run(monkeypatch, args + ["--room", "sofa", "--count", "1"], ["", ""]) == 0
    two = json.loads((data / "train/near/002/metadata.json").read_text())
    assert two["session"] != one["session"] and two["room"] == "sofa"
    assert c.pending(first.parent, 3) == [3]
    assert c.pending(data / "train/far", 2) == [2]
    assert c.pending(data / "test/near", 2) == [1, 2]
    with pytest.raises(FileExistsError):
        c.save(first.parent, 1, b"", {})
    assert json.loads((first / "metadata.json").read_text()) == one


def test_retry_and_quit_leave_no_files(data, monkeypatch):
    monkeypatch.setattr(c, "read_pcm", synthetic)
    assert run(monkeypatch, ["--record", "near"], ["", "r", "", "q"]) == 0
    assert not data.exists()


def test_interrupt_mid_take_keeps_previous(data, monkeypatch):
    calls = []

    def stream(*args):
        calls.append(1)
        if len(calls) == 2:
            yield b"partial"
            raise KeyboardInterrupt
        yield from synthetic(*args)

    monkeypatch.setattr(c, "read_pcm", stream)
    assert run(monkeypatch, ["--record", "normal"], ["", "", ""]) == 130
    assert c.pending(data / "train/normal", 3) == [2, 3]


def test_failed_metadata_write_cannot_count_as_saved(data, monkeypatch):
    def fail(*args, **kwargs):
        raise OSError("disk full")

    monkeypatch.setattr(c.json, "dump", fail)
    folder = data / "train/near"
    with pytest.raises(OSError, match="disk full"):
        c.save(folder, 1, pack("<hh", 10, 20), {})
    assert not list(folder.iterdir())
    assert c.pending(folder, 1) == [1]


def test_short_read_and_digital_silence(data, monkeypatch):
    monkeypatch.setattr(c, "read_pcm", lambda *_: (chunk for chunk in [b"partial"]))
    with pytest.raises(RuntimeError, match="Incomplete"):
        c.record("fake", 4, "Hey Venus")
    monkeypatch.setattr(c, "read_pcm", lambda _, count, deadline: (bytes(4*count) for _ in range(1)))
    assert run(monkeypatch, ["--record", "normal"], ["", "q"]) == 0
    assert not data.exists()


def test_per_channel_flags_and_background_duration(data, monkeypatch):
    pcm = pack("<hh", -32768, 50) * 160
    stats = c.quality(pcm, False)
    assert stats["left"]["clips"] == 160 and "clipping" in stats["left"]["flags"]
    assert stats["right"]["flags"] == ["weak or short"]
    assert c.quality(pcm, True)["right"]["flags"] == []
    monkeypatch.setattr(c, "read_pcm", synthetic)
    assert run(monkeypatch, ["--record", "noise-room", "--split", "validation"], ["", "s"]) == 0
    info = json.loads((data / "validation/noise-room/001/metadata.json").read_text())
    assert info["label"] == "background" and info["seconds"] == c.durations()["background"]
    assert run(monkeypatch, ["--record", "noise-room", "--split", "validation"]) == 0


def test_list_cancel_delete_and_refill_saved_slots(data, monkeypatch, capsys):
    folder = data / "train/normal"
    with monkeypatch.context() as mic:
        mic.setattr(c, "read_pcm", synthetic)
        run(mic, ["--record", "normal", "--room", "sofa", "--count", "3"], [""] * 6)
    capsys.readouterr()
    run(monkeypatch, ["--list", "normal"])
    output = capsys.readouterr().out
    assert "002" in output and "sofa" in output and "Hey Venus" in output
    kept = (folder / "003/metadata.json").read_bytes()
    args = ["--delete", "normal", "001", "2"]
    run(monkeypatch, args, [""])
    assert c.pending(folder, 3) == []
    run(monkeypatch, args, ["DELETE"])
    assert c.pending(folder, 3) == [1, 2]
    assert list(folder.iterdir()) == [folder / "003"]
    monkeypatch.setattr(c, "read_pcm", synthetic)
    run(monkeypatch, ["--record", "normal", "--room", "desk"], ["", "s"])
    assert c.pending(folder, 3) == [2]
    assert (folder / "003/metadata.json").read_bytes() == kept
    assert json.loads((folder / "001/metadata.json").read_text())["room"] == "desk"


def test_delete_partial_take_in_selected_split_via_pi_link(data, tmp_path, monkeypatch):
    for split in ("validation", "train"):
        c.save(data / split / "near", 1, bytes(640), {})
    link = tmp_path / "staged"
    link.symlink_to(data, target_is_directory=True)
    monkeypatch.setattr(c, "DATA", link)
    (data / "validation/near/001/audio.wav").unlink()
    run(monkeypatch, ["--split", "validation", "--delete", "near", "1"], ["DELETE"])
    assert c.pending(data / "validation/near", 1) == [1]
    assert c.pending(data / "train/near", 1) == []


def test_delete_validates_entire_selection_before_removing_anything(data, monkeypatch):
    folder = data / "train/near"
    c.save(folder, 1, bytes(640), {})
    (folder / "003").symlink_to(folder / "001", target_is_directory=True)
    for items in (["near"], ["near", "0"], ["../near", "1"], ["near", "1", "2"],
                  ["near", "1", "3"], ["near", "21"], ["near", "1", "--record", "near"]):
        with pytest.raises(SystemExit):
            run(monkeypatch, ["--delete", *items], ["DELETE"])
    (folder / "001/unrelated.txt").write_text("keep")
    with pytest.raises(SystemExit):
        run(monkeypatch, ["--delete", "near", "1"], ["DELETE"])
    assert (folder / "001/audio.wav").is_file()
    assert (folder / "001/unrelated.txt").read_text() == "keep"


def test_menu_durations_progress_and_run_override(data, monkeypatch, capsys):
    assert c.durations() == c.DEFAULTS
    assert [c.duration_key(k) for k in ("music", "command", "confusers", "noise-music")] == [
        "wake", "command", "negative", "background"]
    monkeypatch.setattr(c, "read_pcm", synthetic)
    # Edit defaults, pick validation, record a command, list it and return.
    keys = ["d", "bad", "0", "4", "6", "", "20", "s", "2",
            "10", "desk", "", "s", "l", "command", "", "q"]
    assert run(monkeypatch, ["--menu"], keys) == 0
    assert c.durations() == dict(c.DEFAULTS, wake=4, command=6, background=20)
    assert (data / "durations.json").stat().st_mode & 0o077 == 0
    take = data / "validation/command/001/metadata.json"
    assert json.loads(take.read_text())["seconds"] == 6
    assert "validation/command/001" in capsys.readouterr().out
    assert run(monkeypatch, ["--record", "near", "--seconds", "2"], ["", "s"]) == 0
    assert json.loads((data / "train/near/001/metadata.json").read_text())["seconds"] == 2
    assert run(monkeypatch, ["--record", "near"], ["d", "5", "", "s"]) == 0
    assert json.loads((data / "train/near/002/metadata.json").read_text())["seconds"] == 5
    assert c.durations()["wake"] == 4


def test_early_finish_closes_mic_before_review_and_keeps_actual_length(data, monkeypatch):
    from contextlib import nullcontext
    closed = []

    def stream(*args):
        try:
            yield pack("<hh", 700, 300) * 20640 + b"x"  # 1.29 s and a partial frame
            pytest.fail("Read after early finish")
        finally:
            closed.append(True)

    monkeypatch.setattr(c.ui, "finish_key", lambda: nullcontext(lambda: True))
    monkeypatch.setattr(c, "read_pcm", stream)
    assert run(monkeypatch, ["--record", "noise-room", "--seconds", "3"], ["", "r", "", "s"]) == 0
    assert closed == [True, True]
    take = data / "train/noise-room/001"
    info = json.loads((take / "metadata.json").read_text())
    assert info["seconds"] == 1.29 and info["limit_seconds"] == 3
    with wave.open(str(take / "audio.wav")) as audio:
        assert audio.getnframes() == 20640


def test_terminal_finish_key_restores_echo_on_interrupt(monkeypatch):
    import os
    import pty
    import termios

    master, slave = pty.openpty()
    try:
        with os.fdopen(slave, "r") as terminal:
            monkeypatch.setattr(sys, "stdin", terminal)
            before = termios.tcgetattr(slave)
            with pytest.raises(KeyboardInterrupt):
                with c.ui.finish_key() as pressed:
                    assert not pressed()
                    os.write(master, b"\n")
                    assert c.ui.select([slave], [], [], 1)[0] and pressed()
                    assert not pressed()
                    raise KeyboardInterrupt
            assert termios.tcgetattr(slave) == before
    finally:
        os.close(master)


def test_menu_and_duration_guards_without_mic(data, monkeypatch, capsys):
    for args in (["--seconds", "5"], ["--record", "normal", "--seconds", "61"],
                 ["--record", "near", "--seconds", "0"], ["--menu", "--status"]):
        with pytest.raises(SystemExit):
            run(monkeypatch, args)
    assert run(monkeypatch, ["--menu"], ["q"]) == 0
    assert run(monkeypatch, ["--status"]) == 0
    assert "Mic disabled" in capsys.readouterr().out
    assert not data.exists()
    data.mkdir()
    (data / "durations.json").write_text(json.dumps(dict(c.DEFAULTS, wake=True)))
    with pytest.raises(SystemExit):
        run(monkeypatch, ["--record", "near"])
