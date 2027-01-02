# Faster end of turn · Trial

Compares today's 700 ms silence timer with Silero VAD plus Smart Turn on
the same audio. The [virtual home](../../README.md#virtual-home) uses Smart Turn
through `serve.py` and Silero through `hear.py`. [Live Voice](../pause.py) uses
`serve.py` too, with its own pause detection instead of Silero. The steps below run on a laptop
without a Pi, ReSpeaker or Core. For the Pi, follow the
[hardware tests](../../docs/hardware-tests.md#5-pauses-and-transcription).

## Setup

Windows, from `venus-app/voice/` with Python 3.11+.

```powershell
python -m venv .venv-turn
.venv-turn\Scripts\python -m pip install -r turn\requirements.txt
.venv-turn\Scripts\python turn\get_models.py
```

## Try it

```powershell
.venv-turn\Scripts\python turn\compare.py --mic
```

Press Enter, say one complete request and stay quiet until the result. Try
some with pauses, such as "turn on the, um... kitchen lights". Ending before
your last word is reported as `CUT OFF`. Audio stays in RAM.

Add `--save` to keep each turn in `turn/recordings/` (ignored by Git), then
rerun the same clips with other settings.

```powershell
.venv-turn\Scripts\python turn\compare.py --replay
.venv-turn\Scripts\python turn\compare.py --replay --hold-ms 300
.venv-turn\Scripts\python turn\compare.py --replay --threshold 0.8
```

Add `--guided` to read a fixed list of phrases aloud and score the text. Add
`--google` to see what Google live hears. That sends each turn, or each replayed
clip, to Google's free tier, which may use and review it. It asks for a key, or reads the
file named by `VENUS_GEMINI_KEY_FILE`. `--whisper` works only on the Pi.

## How it decides

1. Silero reports 200 ms without speech (`--pause-ms`).
2. Smart Turn scores the last 8 seconds from 0 to 1.
3. Finished (`--threshold 0.5`) is `READY` at 400 ms of quiet (`--hold-ms`).
   Venus would start preparing a reply but keep listening.
4. Unfinished keeps waiting. `--unsure-ms 800` answers sooner on scores from 0.1
   to 0.5, but cuts off more long pauses. 1500 ms of quiet is always `READY` (`--fallback-ms`).
5. A voice 8 dB quieter than yours counts at first, since people restart softly.
   After 1000 ms of only faint talk it is treated as a TV and ignored.
6. Speaking again before the reply starts drops it and extends the same request.

The trial never prepares a real reply. `--think-ms 800` stands in for Whisper and Gemini and is
a guess until measured on the Pi. No device command may run before the reply.

## Tests

```powershell
.venv-turn\Scripts\python -m pytest turn
```
