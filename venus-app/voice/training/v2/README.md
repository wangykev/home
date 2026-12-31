# Hey Venus V2 · Recording guide

On the Mac, run these from `venus-app/` with your SSH alias, mount and label.

```sh
bash voice/stage-test.sh my-pi /mnt/data TestStore --training
ssh -o ClearAllForwardings=yes my-pi
```

Run the printed `cd` command on the Pi. Save that path for later. The collector
uses Python 3 and ALSA. It needs no model, virtual environment or internet.

## Interactive collection

```sh
python3 -m training.v2.collect --menu
```

The menu opens automatically on an interactive terminal. Type a category
number or name, then a short room tag without personal details. **D** sets
the four default lengths, **L** lists or removes takes, **S** changes split
and **Q** exits. Use Enter to confirm each choice.

### Speaker tags

Use **P** to set a speaker alias for new speech or press Enter there to clear it.
You can also start the menu with `python3 -m training.v2.collect --speaker resident1`.
The choice lasts until you quit. Background clips always have a null speaker.

To label earlier recordings, quit the collector, then run the following.

```sh
python3 -m training.v2.collect --backfill --speaker resident1
python3 -m training.v2.collect --list near
```

Backfill covers unassigned speech in all splits, including similar phrases.
It skips background sound and the mixed-speaker `near` category. Check UTC
times, rooms and session IDs before tagging specific takes. Numbers can be
reused after deletion. Leave uncertain takes unassigned.

```sh
python3 -m training.v2.collect --tag near 1-3 5 --speaker resident1
python3 -m training.v2.collect --tag near 4 --speaker guest
```

Replace the example numbers with confirmed takes. Use `--split validation`
or `--split test` for other splits. Explicit tags can correct existing labels.
Review the preview and type `APPLY` to save or press Enter to cancel. These
commands only edit metadata and keep the mic off.

### Recording

| Type | Default | What to do after NOW |
|---|---:|---|
| Wake | 3 s | Say “Hey Venus” once, including in the `music` category. |
| Command | 5 s | Say the whole request in one breath. |
| Negative | 3 s | Say just the similar phrase shown. |
| Background | 30 s | Let the room sound play. Keep “Hey Venus” out of the clip. |

Get permission from everyone audible. The mic stays off until you press
Enter at **Record**. The timer includes a half-second lead-in. Watch the
live stereo levels and remaining time. Press Enter after **NOW** to end
early or let the timer expire. Both paths take you to review with the mic off.

Check for clipping or weak signals. Keep difficult examples if you spoke
clearly. A broken read or digital silence on both channels cannot be saved.
Press Enter to save and continue, **S** to save and stop, **R** to retry or
**Q** to discard and stop. Ctrl+C interrupts capture. Only accepted takes
reach disk. Each WAV and its metadata reflect the actual duration.

### Change the length

Use whole seconds from 1 to 60. **D** on the main menu saves defaults
in the private `data/durations.json` across reboots and collector updates.
**D** at the take prompt changes the length for that run only. Existing
recordings keep their original lengths. Direct commands also work.

```sh
python3 -m training.v2.collect --status
python3 -m training.v2.collect --record normal --room desk --count 3
python3 -m training.v2.collect --record noise-music --seconds 20 --count 1
```

## Remove a bad take

Quit the recording prompt first. List the category to check numbers,
room tags, prompts, UTC save times and quality warnings.

```sh
python3 -m training.v2.collect --list normal
python3 -m training.v2.collect --delete normal 2 5
```

Replace the category and numbers with your own. Check the displayed takes
and type `DELETE` to permanently remove their WAVs and metadata. Enter cancels.
These commands leave the microphone off. For a different split, add
`--split validation` or `--split test` to both commands.

Run `python3 -m training.v2.collect --record normal --count 2` to fill the
first two open slots. Other takes keep their original numbers.

## Move the Pi

Wait for **Saved** and the shell prompt. Run `sudo poweroff` when a brief
interruption to all Pi services is OK. Wait until shutdown completes before
unplugging. After boot, reconnect and return to the same folder. You can
also stage a fresh copy of the collector on the same mounted volume.

```sh
python3 -m training.v2.collect --status
python3 -m training.v2.collect --record normal --room sofa
```

Each category resumes at its first missing number. A new room tag or program
run starts a new session without resetting the count. Switch categories freely.

## What to collect

Use `--record` with a name from the progress list. Aim for 160 training
positives across ten conditions. Use `confusers` for similar phrases and
`noise-*` categories for background sound without the wake phrase.
Later, record 20 validation and 20 test positives in separate sessions using
`--split validation` or `--split test`. Each split has its own negatives too.
Keep the test recordings out of training, augmentation and threshold selection.

## Storage

The local `data/` path is Git-ignored, including labels and partial writes.
On staged Pi copies it points to `<mount>/venus-dev/hey-venus-v2/`.
Keep that private directory on the mounted drive. No upload or backup runs.

Each saved `<split>/<category>/<number>/` holds one 16 kHz stereo S16_LE
`audio.wav` and a `metadata.json` with the intended prompt, session ID,
room tag, speaker alias and per-channel quality measurements. Both files are flushed to
disk before the take is marked saved. An interrupted write can leave a
hidden `.pending-*` folder, which never counts toward progress.
