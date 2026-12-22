"""Guided local Hey Venus collection. Run from voice with python3 -m training.v2.collect."""

import argparse
from contextlib import closing
from datetime import datetime, timezone
import json
import os
from pathlib import Path
import re
import sys
import tempfile
import time
from uuid import uuid4
import wave

from main import DEFAULT_DEVICE, SAMPLE_RATE, STEREO, WINDOW_MS, read_pcm
from . import console as ui

DATA = Path(__file__).resolve().parent / "data"
SPLITS = ("train", "validation", "test")
DEFAULTS = {"wake": 3, "command": 5, "negative": 3, "background": 30}
# Reserve separate recording sessions for validation and test before augmentation.
POSITIVES = {
    "near":    ((20, 3, 2), "Close to the array"),
    "normal":  ((20, 2, 3), "Normal speaking distance"),
    "far":     ((20, 3, 2), "Across the room"),
    "soft":    ((16, 2, 2), "Soft voice"),
    "loud":    ((12, 1, 2), "Loud voice"),
    "pace":    ((16, 2, 2), "Alternate quick and slow"),
    "away":    ((16, 2, 2), "Facing away from the array"),
    "music":   ((16, 2, 2), "Music playing"),
    "busy":    ((12, 2, 1), "Other household noise"),
    "command": ((12, 1, 2), "Wake and request in one breath"),
}
CONFUSERS = ("Venus", "Hey", "Hey Vanessa", "Hey genius", "Hey Felix",
             "The planet Venus", "Can you see this?", "Hey, meet us")
REQUESTS = ("turn the lights on", "what time is it", "turn them off", "how is the weather")
PLAN = {
    **POSITIVES,
    "confusers": ((64, 8, 8), "Similar words, no wake phrase"),
    **{f"noise-{name}": ((8, 1, 1), f"Background only • {name}")
       for name in ("room", "fan", "music", "typing", "movement", "tv", "conversation")},
}


def prompt(category, number):
    if category == "confusers":
        return "negative", CONFUSERS[(number - 1) % len(CONFUSERS)]
    if category.startswith("noise-"):
        return "background", "Room sound only"
    suffix = ", " + REQUESTS[(number - 1) % len(REQUESTS)] if category == "command" else ""
    return "positive", "Hey Venus" + suffix


def duration_key(category):
    if category in POSITIVES:
        return "command" if category == "command" else "wake"
    return "negative" if category == "confusers" else "background"


def durations():
    path = DATA / "durations.json"
    if not path.exists():
        return DEFAULTS.copy()
    values = json.loads(path.read_text(encoding="utf-8"))
    if (not isinstance(values, dict) or values.keys() != DEFAULTS.keys()
            or any(type(n) is not int or not 1 <= n <= 60 for n in values.values())):
        raise ValueError(f"Invalid durations in {path}. Use whole seconds from 1 to 60.")
    return values


def edit_durations(values):
    ui.heading("Recording lengths   •   seconds")
    print("  Enter keeps the value shown. Use 1–60 seconds.")
    labels = {"wake": "Hey Venus", "command": "Wake + request",
              "negative": "Similar phrases", "background": "Room sounds"}
    updated = {k: ui.duration(label, values[k]) for k, label in labels.items()}
    DATA.mkdir(mode=0o700, exist_ok=True)
    replace_json(DATA / "durations.json", updated)
    print(ui.styled("  Saved defaults for future takes.", "32"))


def replace_json(dest, values):
    # Stage outside saved take directories so an interrupted edit can't block review.
    with tempfile.TemporaryDirectory(dir=DATA) as tmp:
        path = Path(tmp) / dest.name
        with path.open("x", encoding="utf-8") as f:
            json.dump(values, f, indent=2)
            f.flush()
            os.fsync(f.fileno())
        path.replace(dest)
    sync_directory(dest.parent)


def pending(folder, target):
    """Saved directories are the progress record, including after a reboot."""
    missing = []
    for number in range(1, target + 1):
        take = folder / f"{number:03}"
        if not take.exists():
            missing.append(number)
        elif not all((take / f).is_file() for f in ("audio.wav", "metadata.json")):
            raise RuntimeError(f"Incomplete take at {take}. Check --list {folder.name} "
                               f"--split {folder.parent.name} before continuing.")
    return missing


def sync_directory(path):
    fd = os.open(path, os.O_RDONLY | os.O_DIRECTORY)
    try:
        os.fsync(fd)
    finally:
        os.close(fd)


def speaker_tag(value):
    value = value.strip().lower()
    if not re.fullmatch(r"[a-z0-9][a-z0-9_-]{0,31}", value):
        raise ValueError("Use a short speaker alias with letters, digits, _ or -.")
    return value


def describe(take):
    """Show enough to identify an old take even if a file was removed by hand."""
    try:
        meta = json.loads((take / "metadata.json").read_text(encoding="utf-8"))
        flags = [f"{side} {flag}" for side, stats in meta["channels"].items()
                 for flag in stats["flags"]]
        speaker = "—" if meta.get("label") == "background" else meta.get("speaker") or "unassigned"
        print(f"{take.name}  {meta['saved_utc']}  {meta.get('seconds', '?')}s  room={meta['room']!r}  "
              f"speaker={speaker}  session={meta.get('session', '?')[:8]}  "
              f"{meta['prompt']!r}  {', '.join(flags)}")
    except (FileNotFoundError, ValueError, TypeError, KeyError, AttributeError):
        print(f"{take.name}  missing or unreadable metadata")
    if not (take / "audio.wav").is_file():
        print("     missing audio")


def saved_takes(split, category, numbers=None):
    """Only the dataset root may be a staging link."""
    if category not in PLAN:
        raise ValueError("Unknown category. Run without options to see the categories.")
    folder = DATA / split / category
    if folder.parent.is_symlink() or folder.is_symlink():
        raise ValueError("Refusing a linked split or category.")
    limit = PLAN[category][0][SPLITS.index(split)]
    slots = range(1, limit + 1)
    if numbers is not None:
        if not numbers or any(n not in slots for n in numbers):
            raise ValueError(f"Choose one or more take numbers from 1 to {limit}.")
        slots = sorted(set(numbers))

    selected = {}
    for n in slots:
        take = folder / f"{n:03}"
        if take.is_symlink():
            raise ValueError(f"Refusing a linked take at {take}.")
        if not take.exists() and numbers is None:
            continue
        if not take.is_dir():
            raise ValueError(f"No saved take at {take}.")
        for file in take.iterdir():
            if file.is_symlink() or not file.is_file() or file.name not in ("metadata.json", "audio.wav"):
                raise ValueError(f"Unexpected entry at {file}.")
        selected[take] = take.stat()
    return selected


def check_unchanged(path, original):
    # A concurrent collector may have replaced this slot during confirmation.
    current = path.stat(follow_symlinks=False)
    if not os.path.samestat(current, original) or current.st_ctime_ns != original.st_ctime_ns:
        raise RuntimeError(f"Take changed at {path}. List it again.")


def review(split, category, numbers=None):
    print(f"Mic disabled | {split}/{category} | {DATA.resolve()}")
    selected = saved_takes(split, category, numbers)
    for take in selected:
        describe(take)
    if not selected:
        print("No saved takes.")
    if numbers is None:
        return
    if input("Permanently remove the listed audio and metadata? Type DELETE > ").strip() != "DELETE":
        print("Cancelled. Nothing deleted.")
        return
    for take, original in selected.items():
        check_unchanged(take, original)
        folder = take.parent
        # Remove the slot from progress atomically before unlinking either file.
        removed = folder / f".deleting-{uuid4().hex}"
        take.rename(removed)
        for name in ("audio.wav", "metadata.json"):
            (removed / name).unlink(missing_ok=True)
        removed.rmdir()
        sync_directory(folder)
        print(f"Deleted {split}/{category}/{take.name}")


def take_numbers(items):
    numbers = []
    for item in items:
        first, _, last = item.partition("-")
        if not first.isdecimal() or ("-" in item and not last.isdecimal()):
            raise ValueError("Use take numbers or ranges, e.g. 1-3 5.")
        start, end = int(first), int(last or first)
        if not 1 <= start <= end <= 64:
            raise ValueError(f"Invalid take range {item}.")
        numbers.extend(range(start, end + 1))
    return numbers


def tag_speakers(args):
    """Backfill unassigned speech or correct explicit slots. Never open a WAV."""
    ui.heading(f"Speaker → {args.speaker}   •   Mic disabled")
    print(f"  {DATA.resolve()}")
    if args.backfill:
        print("  Skipping near, background sounds and previously tagged takes.")
        groups = [(split, name, None) for split in SPLITS
                  for name in (*POSITIVES, "confusers") if name != "near"]
    else:
        category, *items = args.tag
        if category.startswith("noise-"):
            raise ValueError("Background sounds have no speaker.")
        groups = [(args.split, category, take_numbers(items))]

    changes = []
    for split, category, numbers in groups:
        count = 0
        for take, original in saved_takes(split, category, numbers).items():
            path = take / "metadata.json"
            before = path.stat()
            meta = json.loads(path.read_text(encoding="utf-8"))
            expected = dict(split=split, category=category, take=int(take.name),
                            label=prompt(category, int(take.name))[0])
            if (not (take / "audio.wav").is_file() or not isinstance(meta, dict)
                    or any(meta.get(k) != v for k, v in expected.items())):
                raise ValueError(f"Incomplete or mismatched take at {take}.")
            old = meta.get("speaker")
            if old == args.speaker or (args.backfill and old is not None):
                continue
            if not args.backfill:
                describe(take)
            changes.append((take, original, before, meta))
            count += 1
        if count:
            print(f"  {split}/{category}   •   {count} to update")
    if not changes:
        print("  No speaker changes needed.")
        return
    if input(f"  Tag {len(changes)} takes as {args.speaker}? Type APPLY > ").strip() != "APPLY":
        print("  Cancelled. Nothing changed.")
        return
    for take, original, before, meta in changes:
        check_unchanged(take, original)
        check_unchanged(take / "metadata.json", before)
        replace_json(take / "metadata.json", dict(meta, speaker=args.speaker))
    print(ui.styled(f"  Tagged {len(changes)} takes as {args.speaker}. Audio unchanged.", "32"))


def save(folder, number, pcm, metadata):
    """Publish a complete WAV and label together. Never replace a prior take."""
    dest = folder / f"{number:03}"
    if dest.exists():
        raise FileExistsError(f"{dest} already saved. Restart to refresh progress.")
    folder.mkdir(parents=True, mode=0o700, exist_ok=True)
    with tempfile.TemporaryDirectory(prefix=".pending-", dir=folder) as tmp:
        stage = Path(tmp)
        with (stage / "audio.wav").open("xb") as raw:
            with wave.open(raw, "wb") as wav:
                wav.setparams((2, 2, SAMPLE_RATE, 0, "NONE", ""))
                wav.writeframes(pcm)
            raw.flush()
            os.fsync(raw.fileno())
        with (stage / "metadata.json").open("x", encoding="utf-8") as info:
            json.dump(metadata, info, indent=2)
            info.flush()
            os.fsync(info.fileno())
        sync_directory(stage)
        stage.rename(dest)
    # Also persist any newly created category, split and data directories.
    for path in (folder, folder.parent, DATA.resolve(), DATA.resolve().parent):
        sync_directory(path)


def record(device, seconds, text):
    """Single bounded stereo read. Never splice across an ALSA failure."""
    count = seconds * SAMPLE_RATE
    pcm = bytearray()
    stop = False
    print(ui.styled(f"  MIC ON   {seconds}s   •   wait for NOW", "1;31"), flush=True)
    try:
        with ui.finish_key() as finish, closing(read_pcm(device, count, time.monotonic() + seconds + 3)) as stream:
            for chunk in stream:
                before = len(pcm)
                pcm.extend(chunk)
                cue = ui.BYTES_PER_SECOND // 2
                if before < cue <= len(pcm):
                    print(ui.styled(f"  NOW   {text}", "1;32") + "   •   Enter to finish", flush=True)
                if len(pcm) >= cue:
                    if finish():
                        # ALSA reads can end mid-sample. Keep only whole 10 ms frames.
                        del pcm[len(pcm) // STEREO.size * STEREO.size:]
                        stop = True
                        break
                    tick = ui.BYTES_PER_SECOND // 10
                    if sys.stdout.isatty() and before // tick != len(pcm) // tick:
                        ui.levels(pcm, seconds)
    finally:
        print(f"\n  MIC OFF   {len(pcm)/ui.BYTES_PER_SECOND:.2f}s captured")
    if not stop and len(pcm) != count * 4:
        raise RuntimeError("Incomplete stereo capture. Nothing saved. Check the array and retry.")
    return pcm


def quality(pcm, background):
    """Flag weak or clipped takes without filtering on the current wake model."""
    stats = {}
    for i, name in enumerate(("left", "right")):
        clips = active = peak = 0
        for pair in STEREO.iter_unpack(pcm):
            samples = pair[i::2]
            peak = max(peak, max(map(abs, samples)))
            clips += samples.count(-32768) + samples.count(32767)
            if sum(v*v for v in samples) > len(samples) * 104**2:  # about -50 dBFS
                active += WINDOW_MS
        flags = []
        if clips:
            flags.append("clipping")
        if peak < 32:
            flags.append("near silence")
        elif not background and active < 200:
            flags.append("weak or short")
        stats[name] = dict(peak=peak, clips=clips, active_ms=active, flags=flags)
    return stats


def dashboard(split, lengths):
    rows = []
    for name, (targets, description) in PLAN.items():
        target = targets[SPLITS.index(split)]
        done = target - len(pending(DATA / split / name, target))
        rows.append((name, done, target, lengths[duration_key(name)], description))
    ui.dashboard(split, rows)


def menu(args):
    """No microphone access until a category and a take are confirmed."""
    names = list(PLAN)
    while True:
        lengths = durations()
        dashboard(args.split, lengths)
        print(ui.styled(f"  P  Speaker [{args.speaker or 'unassigned'}]    D  Durations    "
                        "L  List / delete    S  Split    Q  Quit", "1;36"))
        key = input("  Record category # or choose an option > ").strip().lower()
        if key == "q":
            return
        if key == "p":
            value = input("  Speaker alias for new speech (Enter clears) > ").strip()
            try:
                args.speaker = speaker_tag(value) if value else None
            except ValueError as error:
                print(ui.styled(f"  {error}", "33"))
            continue
        if key == "d":
            edit_durations(lengths)
            continue
        if key == "s":
            index = ui.choice("  [1] Train   [2] Validation   [3] Test > ", ("1", "2", "3"))
            args.split = SPLITS[int(index)-1]
            continue
        listing = key == "l"
        if listing:
            key = input("  Category # to review > ").strip().lower()
        if key in names:
            category = key
        elif key in {str(i) for i in range(1, len(names)+1)}:
            category = names[int(key)-1]
        else:
            print("  Choose a category number or name from the table.")
            continue
        if listing:
            review(args.split, category)
            numbers = input("  Enter to return, or numbers to delete (e.g. 2 5) > ").split()
            if numbers:
                try:
                    review(args.split, category, [int(n) for n in numbers])
                except ValueError as error:
                    print(ui.styled(f"  {error}", "33"))
            continue
        args.room = input(f"  Room tag [{args.room}] > ").strip() or args.room
        record_category(args, category, lengths[duration_key(category)])


def collect(args):
    if args.backfill or args.tag:
        return tag_speakers(args)
    if args.list:
        return review(args.split, args.list)
    if args.delete:
        category, *numbers = args.delete
        return review(args.split, category, [int(n) for n in numbers])
    if args.record:
        seconds = args.seconds or durations()[duration_key(args.record)]
        return record_category(args, args.record, seconds)
    if args.menu or (not args.status and sys.stdin.isatty() and sys.stdout.isatty()):
        return menu(args)
    dashboard(args.split, durations())


def record_category(args, category, seconds):
    split = SPLITS.index(args.split)
    root = DATA / args.split
    targets, description = PLAN[category]
    total = targets[split]
    folder = root / category
    todo = pending(folder, total)
    if not todo:
        print(f"{category} complete for {args.split}. Mic disabled.")
        return
    session = uuid4().hex
    ui.heading(f"{category.upper()}    •    {args.split}    •    {args.room}")
    print(f"  {description}\n  Private stereo WAVs in {folder.resolve()}")
    speaker = None if category.startswith("noise-") else args.speaker
    if not category.startswith("noise-"):
        print(f"  Speaker   •   {speaker or 'unassigned'}")
    print("  Get consent from everyone audible.")
    done = total - len(todo)
    for number in todo[:args.count]:
        label, text = prompt(category, number)
        while True:
            print(f"\n  {ui.bar(done, total)}   {done}/{total} saved   •   Take {number:03}   •   {seconds}s")
            print(ui.styled(f"  {text}", "1"))
            key = ui.choice("  [Enter] Record   [D] Change length   [Q] Stop > ", ("", "d", "q"))
            if key == "q":
                return
            if key == "d":
                seconds = ui.duration("Seconds for this run", seconds)
                continue
            pcm = record(args.device, seconds, text)
            stats = quality(pcm, label == "background")
            for channel, stat in stats.items():
                flags = " / ".join(stat["flags"])
                result = ui.styled(flags, "33") if flags else ui.styled("OK", "32")
                print(f"  {channel:5}   peak {stat['peak']:5}   clips {stat['clips']:4}   "
                      f"active {stat['active_ms']/1000:5.2f}s   {result}")
            if not any(s["peak"] for s in stats.values()):
                print("No signal on either channel. Discarded.")
                del pcm
                continue
            action = ui.choice("  [Enter] Save   [S] Save & stop   [R] Retry   [Q] Discard & stop > ",
                               ("", "s", "r", "q"))
            if action in ("", "s"):
                save(folder, number, pcm, dict(
                    label=label, category=category, prompt=text, split=args.split,
                    session=session, room=args.room, speaker=speaker, take=number, limit_seconds=seconds,
                    seconds=len(pcm) / ui.BYTES_PER_SECOND,
                    saved_utc=datetime.now(timezone.utc).isoformat(), channels=stats,
                ))
                done += 1
                print(ui.styled(f"  Saved {args.split}/{category}/{number:03}   •   {done}/{total}", "32"),
                      flush=True)
                del pcm
                if action == "s":
                    return
                break
            del pcm
            if action != "r":
                return


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--split", choices=SPLITS, help="default train")
    action = parser.add_mutually_exclusive_group()
    action.add_argument("--menu", action="store_true", help="interactive menu (default on a terminal)")
    action.add_argument("--status", action="store_true", help="print progress and exit")
    action.add_argument("--record", choices=PLAN, metavar="CATEGORY", help="collect one category")
    action.add_argument("--list", choices=PLAN, metavar="CATEGORY", help="show saved takes with quality flags")
    action.add_argument("--delete", nargs="+", metavar="ITEM", help="remove saved takes, e.g. --delete normal 2 5")
    action.add_argument("--backfill", action="store_true",
                        help="tag unassigned speech across all splits except near and background")
    action.add_argument("--tag", nargs="+", metavar="ITEM",
                        help="set or correct specific takes, e.g. --tag near 1-3 5 --speaker guest")
    parser.add_argument("--speaker", type=speaker_tag, help="speaker alias for this run")
    parser.add_argument("--room", default="unspecified", help="short anonymous environment tag")
    parser.add_argument("--count", type=int, choices=range(1, 65), metavar="N",
                        help="stop after N accepted takes, otherwise finish this category")
    parser.add_argument("--seconds", type=int, choices=range(1, 61), metavar="N",
                        help="override duration for --record (1–60 seconds)")
    parser.add_argument("--device", default=DEFAULT_DEVICE)
    args = parser.parse_args()
    if (args.backfill or args.tag) and not args.speaker:
        parser.error("--backfill and --tag require --speaker ALIAS")
    if args.backfill and args.split:
        parser.error("--backfill covers all splits. Use --tag for a single split.")
    args.split = args.split or "train"
    if args.seconds is not None and not args.record:
        parser.error("--seconds requires --record CATEGORY")
    old = os.umask(0o077)
    try:
        collect(args)
    except (KeyboardInterrupt, EOFError):
        print("\nStopped. Previously saved takes are kept.")
        return 130
    except (OSError, RuntimeError, ValueError) as error:
        parser.error(str(error))
    finally:
        os.umask(old)
    return 0


if __name__ == "__main__":
    sys.exit(main())
