# How long Venus takes to answer

This covers the time from your last word to Eve's first word, split
into steps that follow each other. Each step's average adds up to the total. The other
columns don't, because each step has its own slowest question.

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

## Now: Smart Turn, an early Whisper and a faster mic

Smart Turn hears whether you've finished. Whisper starts when it says so, usually 0.3
seconds after your last word, and Voice keeps listening while it works. The mic delivers
sound every 20 ms instead of every 125.

2026-12-31, x86_64. The mic delivers 20 ms at a time. Smart Turn ends a question. Eve makes 2.22 s of sound a second (a Pi 5 makes 2.42).

### Answered by Gemini: 18 questions, in seconds

| Step | Average | Middle | 9 in 10 under | Slowest |
|---|--:|--:|--:|--:|
| Silence after your last word, until Whisper starts | 0.32 | 0.32 | 0.41 | 0.41 |
| Whisper turns the question into text, and Voice is sure you've finished | 0.49 | 0.47 | 0.64 | 0.86 |
| Voice notices the text and sends it to Core | 0.03 | 0.03 | 0.04 | 0.04 |
| Core checks for things it can do itself | 0.00 | 0.00 | 0.00 | 0.00 |
| Gemini: open the connection and send the question | 0.00 | 0.00 | 0.00 | 0.00 |
| Gemini: wait for the answer to start coming back | 0.99 | 0.91 | 1.36 | 1.89 |
| Gemini: the rest of the answer, and any second round | 0.30 | 0.00 | 1.39 | 2.38 |
| Eve starts making sound | 0.01 | 0.01 | 0.01 | 0.01 |
| Eve gets through her opening silence to the first word | 0.37 | 0.34 | 0.62 | 0.64 |
| The sound goes from Core to Voice | 0.05 | 0.01 | 0.02 | 0.74 |
| The player collects enough sound to start | 0.05 | 0.06 | 0.08 | 0.08 |
| Silence that plays before the first word | 0.04 | 0.04 | 0.05 | 0.05 |
| **Your last word to her first word** | 2.65 | 2.30 | 3.53 | 4.80 |

Answers with a gap in the sound: 1 of 18, the longest 0.01 s. New connections to Gemini: 0. Too slow, so a backup was asked too: 1. Needed a second round: 4.

### Done by Core itself: 2 questions, in seconds

| Step | Average | Middle | 9 in 10 under | Slowest |
|---|--:|--:|--:|--:|
| Silence after your last word, until Whisper starts | 0.31 | 0.31 | 0.34 | 0.34 |
| Whisper turns the question into text, and Voice is sure you've finished | 0.50 | 0.50 | 0.72 | 0.72 |
| Voice notices the text and sends it to Core | 0.04 | 0.04 | 0.04 | 0.04 |
| Core checks for things it can do itself | 0.00 | 0.00 | 0.00 | 0.00 |
| Gemini: open the connection and send the question | 0.00 | 0.00 | 0.00 | 0.00 |
| Gemini: wait for the answer to start coming back | 0.00 | 0.00 | 0.00 | 0.00 |
| Gemini: the rest of the answer, and any second round | 0.00 | 0.00 | 0.00 | 0.00 |
| Eve starts making sound | 0.01 | 0.01 | 0.01 | 0.01 |
| Eve gets through her opening silence to the first word | 0.21 | 0.21 | 0.21 | 0.21 |
| The sound goes from Core to Voice | 0.01 | 0.01 | 0.01 | 0.01 |
| The player collects enough sound to start | 0.05 | 0.05 | 0.06 | 0.06 |
| Silence that plays before the first word | 0.03 | 0.03 | 0.03 | 0.03 |
| **Your last word to her first word** | 1.15 | 1.15 | 1.41 | 1.41 |

Answers with a gap in the sound: 0 of 2.

Cut off by a one-second pause mid-sentence: 5 of 16.


A second run of the mid-sentence pauses cut off 6 of 12, so 11 of 28 in all. The sentences
it still cuts mostly sound whole at the pause, such as "What's the weather… in San
Francisco?", or Whisper guesses a last word that wasn't said.

## Before, measured right after

2026-12-31, x86_64. The mic delivers 125 ms at a time. A 0.7 s silence ends a question. Eve makes 2.99 s of sound a second (a Pi 5 makes 2.42).

### Answered by Gemini: 18 questions, in seconds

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

### Done by Core itself: 2 questions, in seconds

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

## Measure it again

Core saves these times for every spoken question, in `latency.jsonl` in its data folder.
It never saves the question or the answer. To sum up real use on the Pi, from `voice/`:

    sudo cat /var/lib/venus-core/latency.jsonl > /tmp/latency.jsonl
    python -m benchmark.latency --report /tmp/latency.jsonl

There, a word ends where Voice stops hearing it, since only the benchmark knows when it
really did. To repeat the benchmark, run `bash voice/get-turn.sh`, set
`VENUS_GEMINI_KEY_FILE` and run this. Add `--timer --mic-block 125` for the old way.

    python -m benchmark.latency --core ../build/venus-core --speech ../build/speech --save new.jsonl

Every timing behind the tables is in [latency/](latency/).
