"""Silero hears a pause, Smart Turn decides whether the thought is finished.

TurnDetector takes the same 10 ms, 16 kHz mono frames as meter.SpeechDetector.
READY means start preparing a reply but keep listening. Nothing here opens a mic.
"""

from collections import deque
from pathlib import Path
from time import perf_counter

import numpy as np
import onnxruntime as ort

RATE = 16_000
FRAME_MS = 10
CHUNK = 512      # Silero's fixed 32 ms input at 16 kHz.
CONTEXT = 64     # Samples Silero expects from the previous chunk.
WINDOW = 8 * RATE  # Smart Turn sees the last 8 seconds.
MODELS = Path(__file__).resolve().parent / "models"


def _session(name, threads):
    path = MODELS / name
    if not path.exists():
        raise RuntimeError(f"{name} is missing. Run get_models.py first.")
    options = ort.SessionOptions()
    options.inter_op_num_threads = 1
    options.intra_op_num_threads = threads
    # Otherwise its threads stay busy after each answer, and Whisper takes three times as long.
    options.add_session_config_entry("session.intra_op.allow_spinning", "0")
    return ort.InferenceSession(str(path), options, providers=["CPUExecutionProvider"])


class Silero:
    """Speech probability for each 32 ms chunk. Keeps state between chunks."""

    def __init__(self):
        self.session = _session("silero_vad.onnx", 1)
        self.reset()

    def reset(self):
        self.state = np.zeros((2, 1, 128), np.float32)
        self.context = np.zeros(CONTEXT, np.float32)

    def __call__(self, chunk):
        x = np.concatenate((self.context, chunk))
        out, self.state = self.session.run(
            None, {"input": x[None], "state": self.state, "sr": np.array(RATE, np.int64)})
        self.context = chunk[-CONTEXT:]
        return float(out[0, 0])


def _mel_filters():
    """Whisper's 80 Slaney mel bands over a 400-point FFT."""
    def to_mel(hz):
        return np.where(hz < 1000, hz * 3 / 200,
                        15 + np.log(np.maximum(hz, 1) / 1000) * 27 / np.log(6.4))

    def to_hz(mel):
        return np.where(mel < 15, mel * 200 / 3, 1000 * np.exp((mel - 15) * np.log(6.4) / 27))

    edges = to_hz(np.linspace(0, to_mel(np.array(RATE / 2.)), 82))
    slopes = edges[:, None] - np.linspace(0, RATE / 2, 201)[None]
    width = np.diff(edges)
    bands = np.minimum(-slopes[:-2] / width[:-1, None], slopes[2:] / width[1:, None])
    return np.maximum(0, bands) * (2 / (edges[2:] - edges[:-2]))[:, None]


FILTERS = _mel_filters()
HANN = 0.5 - 0.5 * np.cos(2 * np.pi * np.arange(400) / 400)


def features(audio):
    """Match WhisperFeatureExtractor(chunk_length=8, do_normalize=True) without transformers."""
    audio = np.asarray(audio, np.float64)[-WINDOW:]
    audio = np.pad(audio, (WINDOW - len(audio), 0))  # Smart Turn pads at the start.
    audio = (audio - audio.mean()) / np.sqrt(audio.var() + 1e-7)
    audio = np.pad(audio, 200, mode="reflect")
    frames = np.lib.stride_tricks.sliding_window_view(audio, 400)[::160][:-1]
    power = np.abs(np.fft.rfft(frames * HANN)) ** 2
    # Keep power first. FILTERS @ power.T is over 100 times slower with NumPy on Windows.
    mel = np.log10(np.maximum(power @ FILTERS.T, 1e-10)).T
    return ((np.maximum(mel, mel.max() - 8) + 4) / 4).astype(np.float32, order="C")


class SmartTurn:
    """Probability from 0 to 1 that the speaker has finished."""

    def __init__(self, threads=2):
        self.session = _session("smart-turn-v3.2-cpu.onnx", threads)

    def __call__(self, audio):
        return float(self.session.run(None, {"input_features": features(audio)[None]})[0][0, 0])


class TurnDetector:
    """Ask Smart Turn at `pause_ms` of quiet. READY at `hold_ms` if finished.

    READY is a guess the speaker can overrule. If the state returns to SPEECH,
    drop the prepared reply and treat everything since the start as one request.
    Call commit() when the reply starts, which is the only point of no return.
    Never act on a device before then. `fallback_ms` of quiet is always READY.
    """

    def __init__(self, vad, smart_turn, *, pause_ms=200, hold_ms=400, fallback_ms=1500, threshold=0.5,
                 unsure_ms=1500, unsure=0.1, gate_db=8,
                 background_ms=1000, start_ms=96, pre_roll_ms=500):
        self.vad = vad
        self.smart_turn = smart_turn
        self.pause_ms = pause_ms
        self.hold_ms = hold_ms
        self.fallback_ms = fallback_ms
        self.unsure_ms = unsure_ms
        self.background_ms = background_ms
        self.unsure = unsure
        self.gate = None if gate_db is None else 10 ** (-gate_db / 10)
        self.threshold = threshold
        self.start_chunks = max(1, round(start_ms * RATE / 1000 / CHUNK))
        self.pre_roll = pre_roll_ms * RATE // 1000
        self.reset()

    def reset(self):
        self.vad.reset()
        self.pending = np.zeros(0, np.float32)
        self.audio = deque()       # Chunks of this turn, bounded to 8 seconds.
        self.samples = 0
        self.active = False
        self.voiced = 0            # Consecutive speech chunks before the turn opens.
        self.quiet = 0             # Samples since the last speech chunk.
        self.checked = False       # Smart Turn has already judged this pause.
        self.wait_ms = self.fallback_ms  # Quiet needed after its verdict.
        self.faint = 0             # Fainter speech samples since one at the speaker's level.
        self.background = False
        self.power = self.loud = 0  # Total power and count of this turn's speech chunks.
        self.state = "SILENCE"
        self.reason = None
        self.resumed = 0           # Times the speaker carried on after READY.
        self.checks = []           # (score, inference ms) for each pause.

    @property
    def quiet_ms(self):
        return self.quiet * 1000 // RATE

    def _keep(self, chunk):
        self.audio.append(chunk)
        self.samples += len(chunk)
        limit = WINDOW if self.active else self.pre_roll + self.start_chunks * CHUNK
        while self.samples - len(self.audio[0]) >= limit:
            self.samples -= len(self.audio.popleft())

    def step(self, frame: bytes) -> str:
        """Consume one frame and return SILENCE, SPEECH, PAUSE or READY."""
        samples = np.frombuffer(frame, "<i2").astype(np.float32) / 32768
        self.pending = np.concatenate((self.pending, samples))
        while len(self.pending) >= CHUNK:
            chunk, self.pending = self.pending[:CHUNK], self.pending[CHUNK:]
            self._chunk(chunk)
        return self.state

    def commit(self):
        """The reply is starting. Rearm for the next request."""
        self.reset()

    def _chunk(self, chunk):
        self._keep(chunk)
        # Silero's usual hysteresis. Speech is easier to continue than to start.
        speech = self.vad(chunk) >= (0.35 if self.active else 0.5)
        faint = False
        if speech and self.gate is not None:
            power = float(chunk @ chunk) / CHUNK
            if not self.loud or power >= self.gate * self.power / self.loud:
                self.power += power
                self.loud += 1
                self.faint = 0
                self.background = False
            else:
                faint = True
        if not self.active:
            self.voiced = self.voiced + 1 if speech else 0
            if self.voiced < self.start_chunks:
                return
            self.active = True
            self.faint = 0
        # People trail off and restart softly, so a faint voice counts at first.
        # After `background_ms` of nothing but faint talk, it is a TV or another room.
        if faint:
            self.faint += CHUNK
            if self.background:
                speech = False
            elif self.faint * 1000 // RATE >= self.background_ms:
                self.background = True
                self.state, self.reason = "READY", "background voice"
                return
        if speech:
            self.resumed += self.state == "READY"
            self.quiet = 0
            self.checked = False
            self.wait_ms = self.fallback_ms
            self.state = "SPEECH"
            return
        self.quiet += CHUNK
        if self.state == "READY":
            return
        self.state = "PAUSE"
        if not self.checked and self.quiet_ms >= self.pause_ms:
            self.checked = True
            started = perf_counter()
            score = self.smart_turn(np.concatenate(self.audio))
            self.checks.append((score, (perf_counter() - started) * 1000))
            if score >= self.threshold:
                self.wait_ms, self.reason = self.hold_ms, "finished"
            elif score >= self.unsure:
                self.wait_ms, self.reason = self.unsure_ms, "unsure"
            else:
                self.wait_ms, self.reason = self.fallback_ms, "long pause"
        if self.checked and self.quiet_ms >= self.wait_ms:
            self.state = "READY"
