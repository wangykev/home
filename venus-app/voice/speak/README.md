# Choosing a voice · Laptop trial

Plays the same five made-up Venus answers from Fish Audio S3 Pro and ElevenLabs
v4 Turbo on a page that hides which is which. Venus uses the winner, Jessica on
ElevenLabs, for [spoken answers](../../README.md#spoken-answers).

## Setup

Windows, from `venus-app/voice/` with Python 3.11+.

```powershell
python -m venv .venv-speak
.venv-speak\Scripts\python -m pip install "websockets>=16,<18" "pytest>=8"
```

Create an API key at each service. Save each one alone in a file, outside Git:

- `%USERPROFILE%\.venus\fish.key`
- `%USERPROFILE%\.venus\elevenlabs.key` (needs Text to Speech; `--voices` also needs to read voices)

## Try it

```powershell
.venv-speak\Scripts\python speak\audition.py
```

The page opens when the clips are ready. Audio stays in `speak/recordings/`
(ignored by Git). To try other voices, list them and pass their IDs:

```powershell
.venv-speak\Scripts\python speak\audition.py --voices
.venv-speak\Scripts\python speak\audition.py --fish-voice ID --eleven-voice ID
```

Give several voices from one service to compare only those, on fewer answers to save time:

```powershell
.venv-speak\Scripts\python speak\audition.py --eleven-voice Sarah=ID Bella=ID --answers 2 5
```

Fish uses its free model, which took about 40 seconds to start when tried. Add
`--fish-model s3-pro` to time the paid one, which needs API credit. Each run uses
several hundred characters of the ElevenLabs monthly allowance.

## Tests

```powershell
.venv-speak\Scripts\python -m pytest speak
```
