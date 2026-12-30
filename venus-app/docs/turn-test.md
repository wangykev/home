# Pi test: faster replies and better transcription

We need your Pi, ReSpeaker and voice to answer two questions:

1. **Does the new detector know when you've finished talking?** Today Venus waits
   for 700 ms of quiet, so a pause mid-sentence cuts you off. The new one listens
   for whether the sentence sounds finished.
2. **Should Venus use Google live or Whisper to turn speech into text?**

You read 20 short phrases aloud and the tool scores everything. Nothing here
changes the installed Venus. There are no replies, lights or device commands.

## Before you start

- **Google will get your audio.** From each Enter until `Mic off`, everything the
  mic hears goes to Google's free tier, which can use it to improve products and
  have people review it. Tell anyone nearby and don't say anything private. To
  skip this, leave `--google` out of the command in step 3.
- **A free-tier Gemini key** from [AI Studio](https://aistudio.google.com/apikey).
  Don't use the paid search key.
- **Your `speech-bench.XXXXXXXX` folder** on the Pi, from the earlier Whisper
  tests. To find it, run `ls -d /mnt/data/venus-dev/speech-bench.*` on the Pi with
  your own mount path. If it's gone, make a new one with
  [M6.1d](../README.md#m61d--whisper-on-the-pi).

## 1. Get the code (Mac)

From your copy of the repo:

```sh
git fetch
git switch kevin
git pull
cd venus-app
```

## 2. Put it on the Pi (Mac)

Use your own SSH alias, mount path, volume label and folder name:

```sh
bash voice/benchmark/run.sh my-pi /mnt/data TestStore speech-bench.XXXXXXXX --turn
```

This makes a new private `turn.*` folder, downloads two small models and runs the
tests with the mic off. It should say `20 passed` and then print two lines, starting
`On the Pi:` and `Then:`. You need both in the next step.

## 3. Read the 20 phrases (Pi)

Stop anything else using the ReSpeaker. Connect with `ssh my-pi`, run the `cd`
line from step 2, then:

```sh
.venv/bin/python -B voice/turn/compare.py --pi --guided --google --whisper
```

Paste the key at the hidden prompt. For each phrase:

1. Press Enter and wait for `Listening`.
2. Read it in your normal voice from where you'd normally talk to Venus. **At `…`,
   stop for about a second**, as if thinking.
3. Stay quiet until the result appears.

If you misread one, type `r` and Enter to redo it. `q` stops early and still
prints the totals.

## 4. Try it with the TV on (Pi)

Put a TV or some talking on quietly in the background. Run this and ask about
five things in your own words, then enter `q`:

```sh
.venv/bin/python -B voice/turn/compare.py --pi --google --whisper
```

There's no score here because the tool doesn't know what you meant to say. Note
any text that's wrong.

## 5. Send back

- All the terminal output from steps 3 and 4. It includes everything you said but
  not the key.
- Which Pi model it is, and roughly how far you were from the mic.
- Whether anything felt slow or got you wrong.

## Reading the results

| You see | Meaning |
|---|---|
| `Old` | Today's 700 ms timer |
| `New` | The new detector |
| `CUT OFF` | It stopped listening before your last word. This is the worst result |
| `reply starts … ms` | Wait after your last word, assuming 800 ms to prepare an answer |
| `checked in … ms` | How long the Pi took to judge a pause. Under 200 ms is good |
| `Google … words ready` | Wait after your last word until Google's text was right and stayed the same |
| `Whisper … took` | Time to turn the finished recording into text on the Pi |
| `✓` `✗` | Whether the words matched the phrase exactly |

What we got on Kevin's laptop with other people's clean recordings, for comparison:

| | Result |
|---|---|
| Old, 1-second pause mid-sentence | Cut off 97 of 100 |
| New, 1-second pause mid-sentence | Cut off 2 of 100 |
| Google live, exactly right | 54 of 60 |
| Whisper, exactly right | 47 of 60 |

## If something goes wrong

| Problem | Try |
|---|---|
| `Google failed` | Check the key and the Pi's internet. If it mentions quota or 429, wait a minute, then type `r` to redo that phrase |
| `No speech heard` | Move closer. Check the ReSpeaker is plugged in |
| `ALSA stream ended early` | Something else is using the mic. Close it and try again |
| `Use the original speech-bench directory` | That folder has no Whisper build. Use another, or make one with M6.1d |

To keep recordings on the Pi for replaying with other settings, add `--save` in
step 3 or 4. They go in `voice/turn/recordings/` inside the `turn.*` folder. Delete
that folder when you're done.
