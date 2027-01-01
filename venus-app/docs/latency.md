# How long Venus takes to answer

This covers the time from your last word to Eve's first word, split
into steps that follow each other. Each step's average adds up to the total. The other
columns don't, because each step has its own slowest question.

Both ways to talk to Venus now use Gemini's live transcription, with Whisper as the backup:
[the virtual home](#the-virtual-home-gemini-listens) in the browser, and
[the Pi](#the-pi-gemini-listens).

## The virtual home: Gemini listens

On January 1, 2027, the same recordings went to the virtual home with Gemini listening and
with Whisper, taking turns. Gemini hears you while you talk, so your words are ready when you
stop. Whisper starts at the pause.

| Average, in seconds | Gemini | Whisper |
|---|--:|--:|
| Venus has your words and is sure you've finished | 0.53 | 1.02 |
| Your last word to her first word, questions | 2.45 | 2.91 |
| Your last word to her first word, lights | 1.74 | 1.73 |

- **The gain is about half a second**, all in the first row. Most of the rest is waiting for
  Gemini's answer, which varies from minute to minute whoever listens. An earlier
  run the same day averaged 2.30 and 2.74.
- **Lights** change about 0.5 seconds sooner, but Venus says so no sooner. The page held every
  answer until 1.6 seconds after your last word, in case you added something. It no longer
  does, so these numbers are from before that change.
- **Pauses** aren't cut off less often. Over three runs, a one-second pause
  mid-sentence made Venus ask too early in 17 of 44 with Gemini and 15 of 44 with Whisper.
  She kept listening, and got the whole sentence afterwards in all 17 with Gemini.
  Whether she then answered it properly wasn't tested.
- **Noise** wasn't tested. Every recording was Eve's clear voice in silence, where both got
  every word right.

This was a PC too. Eve ran on one core, a bit faster than on a Pi. Whisper used eight threads,
so it would be slower on a Pi. The page was a stand-in that follows its rules, and the time
for the browser's mic and speaker isn't included.

2027-01-01, x86_64. Eve makes 3.3 s of sound a second.

### Gemini listens: questions, 18 times, in seconds

| Step | Average | Middle | 9 in 10 under | Slowest |
|---|--:|--:|--:|--:|
| Venus has your words and is sure you've finished | 0.53 | 0.51 | 0.60 | 0.60 |
| The answer is ready to say | 1.53 | 1.31 | 2.77 | 3.89 |
| Eve makes her first word | 0.24 | 0.25 | 0.35 | 0.37 |
| Held back, in case you add something | 0.01 | 0.00 | 0.03 | 0.12 |
| The speaker starts, and silence before the first word | 0.15 | 0.16 | 0.16 | 0.17 |
| **Your last word to her first word** | 2.45 | 2.23 | 3.74 | 5.02 |

Every word right: 18 of 18. Ended too early: 0. Gaps in the sound: 4, the longest 0.04 s.

### Gemini listens: the light, 2 times, in seconds

| Step | Average | Middle | 9 in 10 under | Slowest |
|---|--:|--:|--:|--:|
| Venus has your words and is sure you've finished | 0.52 | 0.52 | 0.52 | 0.52 |
| The answer is ready to say | 0.02 | 0.02 | 0.02 | 0.02 |
| Eve makes her first word | 0.22 | 0.22 | 0.24 | 0.24 |
| Held back, in case you add something | 0.82 | 0.82 | 0.83 | 0.83 |
| The speaker starts, and silence before the first word | 0.16 | 0.16 | 0.16 | 0.16 |
| **Your last word to her first word** | 1.74 | 1.74 | 1.74 | 1.74 |

Every word right: 2 of 2. Ended too early: 0. Gaps in the sound: 0.

Gemini listens: asked too early at a one-second pause mid-sentence: 5 of 13. The rest still arrived in 5 of those.

### Whisper listens: questions, 18 times, in seconds

| Step | Average | Middle | 9 in 10 under | Slowest |
|---|--:|--:|--:|--:|
| Venus has your words and is sure you've finished | 1.02 | 0.99 | 1.29 | 1.37 |
| The answer is ready to say | 1.47 | 1.07 | 3.32 | 3.37 |
| Eve makes her first word | 0.26 | 0.26 | 0.40 | 0.42 |
| Held back, in case you add something | 0.00 | 0.00 | 0.00 | 0.00 |
| The speaker starts, and silence before the first word | 0.15 | 0.16 | 0.16 | 0.17 |
| **Your last word to her first word** | 2.91 | 2.50 | 4.64 | 4.70 |

Every word right: 18 of 18. Ended too early: 0. Gaps in the sound: 4, the longest 0.05 s.

### Whisper listens: the light, 2 times, in seconds

| Step | Average | Middle | 9 in 10 under | Slowest |
|---|--:|--:|--:|--:|
| Venus has your words and is sure you've finished | 1.06 | 1.06 | 1.10 | 1.10 |
| The answer is ready to say | 0.01 | 0.01 | 0.01 | 0.01 |
| Eve makes her first word | 0.30 | 0.30 | 0.34 | 0.34 |
| Held back, in case you add something | 0.21 | 0.21 | 0.22 | 0.22 |
| The speaker starts, and silence before the first word | 0.15 | 0.15 | 0.15 | 0.15 |
| **Your last word to her first word** | 1.73 | 1.73 | 1.73 | 1.73 |

Every word right: 2 of 2. Ended too early: 0. Gaps in the sound: 0.

Whisper listens: asked too early at a one-second pause mid-sentence: 6 of 13. The rest still arrived in 6 of those.

To repeat it, set up the [virtual home](../README.md#virtual-home) and Voice's
[`warm` program](../README.md#m61e--tune-whisper-on-the-pi) on Linux. Build Core as
`build/venus-core`, set `VENUS_GEMINI_KEY_FILE`, and run this from `voice/`. It takes about
six minutes. Spotify, the TV and your reminders are left out of it.

    python -m benchmark.listen --save listen.jsonl

## The Pi: Gemini listens

**This ran on a PC, not on the Pi**, with the Pi's programs. What was real and what
wasn't is [below](#the-pi-before-gemini). Voice sends the sound of a request to Core
while you speak. Core passes it to Gemini and uses the virtual home's rules to decide when
you've finished.

| Average, in seconds | Gemini | Whisper |
|---|--:|--:|
| Core has your words and is sure you've finished | 0.59 | 0.83 |
| Your last word to her first word, questions | 2.15 | 2.67 |
| Your last word to her first word, lights | 0.81 | 1.03 |

- **Listening saves about 0.25 seconds here.** The rest of the difference for questions is
  Gemini answering faster during that run, so don't count on it. Whisper is probably slower
  on a Pi, which would make the gain bigger there.
- **Pauses** of a second mid-sentence cut off 4 of 12 with Gemini and 6 of 16 with Whisper.
  Two shorter Gemini runs had 5 of 16 and 6 of 14. That's no real difference.
- **Gaps** in Eve's sound: none in either.
- With a key that doesn't work, every request went to Whisper instead.
- **Noise** wasn't tested.

### With Gemini

2027-01-01, x86_64. The mic delivers 20 ms at a time. Smart Turn ends a question. Eve makes 3.45 s of sound a second (a Pi 5 makes 2.42).

#### Answered by Gemini: 18 questions, in seconds

| Step | Average | Middle | 9 in 10 under | Slowest |
|---|--:|--:|--:|--:|
| Silence after your last word, until Whisper starts, or Gemini has the words and you've finished | 0.56 | 0.53 | 0.69 | 0.69 |
| Voice notices the text and sends it to Core | 0.03 | 0.01 | 0.14 | 0.24 |
| Gemini: wait for the answer to start coming back | 1.14 | 0.82 | 2.34 | 3.22 |
| Gemini: the rest of the answer, and any second round | 0.08 | 0.00 | 0.70 | 0.82 |
| Eve starts making sound | 0.01 | 0.01 | 0.01 | 0.07 |
| Eve gets through her opening silence to the first word | 0.23 | 0.23 | 0.31 | 0.35 |
| The sound goes from Core to Voice | 0.01 | 0.01 | 0.02 | 0.02 |
| The player collects enough sound to start | 0.04 | 0.04 | 0.04 | 0.06 |
| Silence that plays before the first word | 0.04 | 0.04 | 0.04 | 0.06 |
| **Your last word to her first word** | 2.15 | 1.83 | 3.44 | 4.16 |

Answers with a gap in the sound: 0 of 18. Heard live by Gemini: 18. New connections to Gemini: 0. Too slow, so a backup was asked too: 3. Needed a second round: 2.

#### Done by Core itself: 2 questions, in seconds

| Step | Average | Middle | 9 in 10 under | Slowest |
|---|--:|--:|--:|--:|
| Silence after your last word, until Whisper starts, or Gemini has the words and you've finished | 0.54 | 0.54 | 0.54 | 0.54 |
| Voice notices the text and sends it to Core | 0.01 | 0.01 | 0.01 | 0.01 |
| Eve starts making sound | 0.01 | 0.01 | 0.01 | 0.01 |
| Eve gets through her opening silence to the first word | 0.17 | 0.17 | 0.17 | 0.17 |
| The sound goes from Core to Voice | 0.01 | 0.01 | 0.01 | 0.01 |
| The player collects enough sound to start | 0.04 | 0.04 | 0.04 | 0.04 |
| Silence that plays before the first word | 0.03 | 0.03 | 0.04 | 0.04 |
| **Your last word to her first word** | 0.81 | 0.81 | 0.82 | 0.82 |

Answers with a gap in the sound: 0 of 2. Heard live by Gemini: 2.

Cut off by a one-second pause mid-sentence: 4 of 12.

### With Whisper

2027-01-01, x86_64. The mic delivers 20 ms at a time. Smart Turn ends a question. Eve makes 3.38 s of sound a second (a Pi 5 makes 2.42).

#### Answered by Gemini: 18 questions, in seconds

| Step | Average | Middle | 9 in 10 under | Slowest |
|---|--:|--:|--:|--:|
| Silence after your last word, until Whisper starts, or Gemini has the words and you've finished | 0.31 | 0.31 | 0.35 | 0.35 |
| Whisper turns the question into text, and Voice is sure you've finished (Gemini: done already) | 0.49 | 0.48 | 0.62 | 0.74 |
| Voice notices the text and sends it to Core | 0.03 | 0.03 | 0.04 | 0.04 |
| Gemini: wait for the answer to start coming back | 1.36 | 1.47 | 1.83 | 3.30 |
| Gemini: the rest of the answer, and any second round | 0.15 | 0.00 | 0.71 | 1.36 |
| Eve starts making sound | 0.01 | 0.01 | 0.01 | 0.02 |
| Eve gets through her opening silence to the first word | 0.20 | 0.21 | 0.25 | 0.26 |
| The sound goes from Core to Voice | 0.04 | 0.01 | 0.02 | 0.50 |
| The player collects enough sound to start | 0.04 | 0.04 | 0.06 | 0.08 |
| Silence that plays before the first word | 0.04 | 0.04 | 0.04 | 0.06 |
| **Your last word to her first word** | 2.67 | 2.66 | 3.26 | 4.54 |

Answers with a gap in the sound: 0 of 18. Heard live by Gemini: 0. New connections to Gemini: 0. Too slow, so a backup was asked too: 8. Needed a second round: 3.

#### Done by Core itself: 2 questions, in seconds

| Step | Average | Middle | 9 in 10 under | Slowest |
|---|--:|--:|--:|--:|
| Silence after your last word, until Whisper starts, or Gemini has the words and you've finished | 0.32 | 0.32 | 0.36 | 0.36 |
| Whisper turns the question into text, and Voice is sure you've finished (Gemini: done already) | 0.40 | 0.40 | 0.45 | 0.45 |
| Voice notices the text and sends it to Core | 0.03 | 0.03 | 0.04 | 0.04 |
| Eve starts making sound | 0.01 | 0.01 | 0.01 | 0.01 |
| Eve gets through her opening silence to the first word | 0.18 | 0.18 | 0.18 | 0.18 |
| The sound goes from Core to Voice | 0.01 | 0.01 | 0.02 | 0.02 |
| The player collects enough sound to start | 0.05 | 0.05 | 0.06 | 0.06 |
| Silence that plays before the first word | 0.03 | 0.03 | 0.04 | 0.04 |
| **Your last word to her first word** | 1.03 | 1.03 | 1.06 | 1.06 |

Answers with a gap in the sound: 0 of 2. Heard live by Gemini: 0.

Cut off by a one-second pause mid-sentence: 6 of 16.

## The Pi before Gemini

From December 31, 2026, when Whisper did all the listening.

**This ran on a PC, not on the Pi.** Ten spoken questions were asked twice. Voice's
end-of-speech check, Whisper, Core, Gemini, Smart Turn and Eve were real. The wake word, mic, player,
lights and board were stand-ins. What that means for each number:

- **Eve** ran on one core at close to a Pi 5's speed. Her speed is shown above each table.
- **Whisper** ran at this PC's speed. Its time on the Pi hasn't been measured, and is
  probably longer.
- **The mic** was a stand-in that delivers sound the way `arecord` is told to. Whether the
  ReSpeaker accepts 20 ms hasn't been checked.
- **Pauses mid-sentence** are Eve's sentences with a second of silence put in. People
  usually stretch a word when they hesitate, which is easier to hear.
- **The player** follows aplay's rule of waiting for 120 ms of sound. The time to open the
  speaker isn't included.
- **Gemini** varies from minute to minute. It stayed connected between these questions. A
  new connection, needed after about 90 quiet seconds, took about 0.05 s from here.

### Smart Turn, an early Whisper and a faster mic

Whisper starts about 0.3 seconds after your last word, and Voice keeps listening while it
works. How you sounded and what you said then decide together whether you've finished.
The mic delivers sound every 20 ms instead of every 125.

The PC was slower in this run than in the one before, which shows in Whisper's and Eve's
steps. A run an hour earlier, with simpler rules for the words, averaged 2.65 s.

2026-12-31, x86_64. The mic delivers 20 ms at a time. Smart Turn ends a question. Eve makes 2.49 s of sound a second (a Pi 5 makes 2.42).

#### Answered by Gemini: 18 questions, in seconds

| Step | Average | Middle | 9 in 10 under | Slowest |
|---|--:|--:|--:|--:|
| Silence after your last word, until Whisper starts | 0.31 | 0.31 | 0.37 | 0.37 |
| Whisper turns the question into text, and Voice is sure you've finished | 0.60 | 0.59 | 0.86 | 0.94 |
| Voice notices the text and sends it to Core | 0.03 | 0.04 | 0.04 | 0.04 |
| Core checks for things it can do itself | 0.00 | 0.00 | 0.00 | 0.00 |
| Gemini: open the connection and send the question | 0.00 | 0.00 | 0.00 | 0.00 |
| Gemini: wait for the answer to start coming back | 1.07 | 0.80 | 2.84 | 3.29 |
| Gemini: the rest of the answer, and any second round | 0.16 | 0.00 | 1.21 | 1.74 |
| Eve starts making sound | 0.01 | 0.01 | 0.01 | 0.01 |
| Eve gets through her opening silence to the first word | 0.48 | 0.49 | 0.80 | 0.81 |
| The sound goes from Core to Voice | 0.01 | 0.01 | 0.01 | 0.02 |
| The player collects enough sound to start | 0.09 | 0.06 | 0.24 | 0.34 |
| Silence that plays before the first word | 0.04 | 0.04 | 0.04 | 0.05 |
| **Your last word to her first word** | 2.80 | 2.57 | 4.64 | 4.82 |

Answers with a gap in the sound: 4 of 18, the longest 0.14 s. New connections to Gemini: 0. Too slow, so a backup was asked too: 2. Needed a second round: 3.

#### Done by Core itself: 2 questions, in seconds

| Step | Average | Middle | 9 in 10 under | Slowest |
|---|--:|--:|--:|--:|
| Silence after your last word, until Whisper starts | 0.31 | 0.31 | 0.34 | 0.34 |
| Whisper turns the question into text, and Voice is sure you've finished | 0.55 | 0.55 | 0.72 | 0.72 |
| Voice notices the text and sends it to Core | 0.03 | 0.03 | 0.04 | 0.04 |
| Core checks for things it can do itself | 0.00 | 0.00 | 0.00 | 0.00 |
| Gemini: open the connection and send the question | 0.00 | 0.00 | 0.00 | 0.00 |
| Gemini: wait for the answer to start coming back | 0.00 | 0.00 | 0.00 | 0.00 |
| Gemini: the rest of the answer, and any second round | 0.00 | 0.00 | 0.00 | 0.00 |
| Eve starts making sound | 0.01 | 0.01 | 0.01 | 0.01 |
| Eve gets through her opening silence to the first word | 0.42 | 0.42 | 0.57 | 0.57 |
| The sound goes from Core to Voice | 0.01 | 0.01 | 0.02 | 0.02 |
| The player collects enough sound to start | 0.16 | 0.16 | 0.24 | 0.24 |
| Silence that plays before the first word | 0.03 | 0.03 | 0.04 | 0.04 |
| **Your last word to her first word** | 1.52 | 1.52 | 1.95 | 1.95 |

Answers with a gap in the sound: 0 of 2.

Cut off by a one-second pause mid-sentence: 5 of 14.


### Before that

2026-12-31, x86_64. The mic delivers 125 ms at a time. A 0.7 s silence ends a question. Eve makes 2.99 s of sound a second (a Pi 5 makes 2.42).

#### Answered by Gemini: 18 questions, in seconds

| Step | Average | Middle | 9 in 10 under | Slowest |
|---|--:|--:|--:|--:|
| Silence after your last word, until Whisper starts | 0.75 | 0.75 | 0.82 | 0.82 |
| Whisper turns the question into text, and Voice is sure you've finished | 0.56 | 0.47 | 0.98 | 1.13 |
| Voice notices the text and sends it to Core | 0.07 | 0.06 | 0.12 | 0.13 |
| Core checks for things it can do itself | 0.00 | 0.00 | 0.00 | 0.00 |
| Gemini: open the connection and send the question | 0.00 | 0.00 | 0.00 | 0.00 |
| Gemini: wait for the answer to start coming back | 0.88 | 0.74 | 1.66 | 3.34 |
| Gemini: the rest of the answer, and any second round | 0.64 | 0.00 | 3.26 | 3.43 |
| Eve starts making sound | 0.01 | 0.01 | 0.01 | 0.01 |
| Eve gets through her opening silence to the first word | 0.26 | 0.23 | 0.33 | 0.73 |
| The sound goes from Core to Voice | 0.06 | 0.06 | 0.10 | 0.12 |
| The player collects enough sound to start | 0.06 | 0.00 | 0.13 | 0.25 |
| Silence that plays before the first word | 0.04 | 0.04 | 0.04 | 0.20 |
| **Your last word to her first word** | 3.32 | 2.71 | 5.38 | 5.85 |

Answers with a gap in the sound: 0 of 18. New connections to Gemini: 0. Too slow, so a backup was asked too: 2. Needed a second round: 5.

#### Done by Core itself: 2 questions, in seconds

| Step | Average | Middle | 9 in 10 under | Slowest |
|---|--:|--:|--:|--:|
| Silence after your last word, until Whisper starts | 0.73 | 0.73 | 0.73 | 0.73 |
| Whisper turns the question into text, and Voice is sure you've finished | 0.43 | 0.43 | 0.50 | 0.50 |
| Voice notices the text and sends it to Core | 0.01 | 0.01 | 0.01 | 0.01 |
| Core checks for things it can do itself | 0.00 | 0.00 | 0.00 | 0.00 |
| Gemini: open the connection and send the question | 0.00 | 0.00 | 0.00 | 0.00 |
| Gemini: wait for the answer to start coming back | 0.00 | 0.00 | 0.00 | 0.00 |
| Gemini: the rest of the answer, and any second round | 0.00 | 0.00 | 0.00 | 0.00 |
| Eve starts making sound | 0.00 | 0.00 | 0.01 | 0.01 |
| Eve gets through her opening silence to the first word | 0.20 | 0.20 | 0.22 | 0.22 |
| The sound goes from Core to Voice | 0.04 | 0.04 | 0.06 | 0.06 |
| The player collects enough sound to start | 0.06 | 0.06 | 0.13 | 0.13 |
| Silence that plays before the first word | 0.04 | 0.04 | 0.04 | 0.04 |
| **Your last word to her first word** | 1.52 | 1.52 | 1.52 | 1.52 |

Answers with a gap in the sound: 0 of 2.

Cut off by a one-second pause mid-sentence: 15 of 15.

## Measure the Pi again

Core saves these times for every spoken question, in `latency.jsonl` in its data folder.
It never saves the question or the answer. To sum up real use on the Pi, from `voice/`:

    sudo cat /var/lib/venus-core/latency.jsonl > /tmp/latency.jsonl
    python -m benchmark.latency --report /tmp/latency.jsonl

There, a word ends where Voice stops hearing it, since only the benchmark knows when it
really did. To repeat the benchmark, run `bash voice/get-turn.sh`, set
`VENUS_GEMINI_KEY_FILE` and run this. Add
`--ears whisper` to listen with Whisper, and `--timer --mic-block 125` too for the oldest way.

    PYTHONPATH=voice .venv/bin/python -B -m benchmark.latency --save new.jsonl

Every timing behind the tables is in [latency/](latency/).
