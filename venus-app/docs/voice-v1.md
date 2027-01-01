# Voice protocol v1

M5 connects the foreground Voice test to development Core. Core counts and
discards PCM. It never saves audio or calls a provider. Playback and device
commands are still simulated locally.

## Connect

Voice connects to `ws://127.0.0.1:18100/ws/voice` directly or over the
SSH reverse tunnel. Override the loopback URL with `VENUS_CORE_WS`. Core
only registers the endpoint with a 64-character lowercase hex
`VENUS_VOICE_TOKEN` (32 random bytes). Voice sends it as a Bearer credential
in the Authorization header. One local connection, no browser Origin,
redirects, proxies or compression. Keep credentials out of logs and Git.

Each JSON line below is one WebSocket text message (max 4096 bytes).
Voice sends hello first and waits for ready before starting capture.

```json
{"type":"hello","version":1,"capabilities":["pcm"],"muted":false,"available":true}
{"type":"ready","version":1,"capabilities":["pcm"]}
```

Reject incompatible versions and missing PCM. Voice pings every three
seconds. While idle send **zero audio**. State changes use
`{"type":"state","muted":true,"available":true}`. Core cancels an active
turn and blocks wakes while muted or unavailable. M5 has no hardware mute
control. A future mute input must also stop capture, clear history and stop
monitoring locally before reporting the state.

## One turn

Voice generates a fresh 32-character lowercase hex UUID for every wake
and follow-up. Only one turn can be open. On wake send the first event.
After speech confirmation send the second, with the same reason. A
follow-up sends both at speech onset with reason `follow_up`.

```json
{"type":"wake","session_id":"0123456789abcdef0123456789abcdef","reason":"wake_word"}
{"type":"audio_start","session_id":"0123456789abcdef0123456789abcdef","reason":"wake_word","format":"S16_LE","rate_hz":16000,"channels":1}
```

Voice selects one channel from the stereo capture. Its three-second RAM
history stays local except for up to 300 ms of default pre-roll and the
speech onset window. Stream raw PCM in binary messages as speech arrives.
Each contains five 10 ms frames (1600 bytes). Only the last may be shorter,
with a whole number of samples. Limit audio to 20 seconds (640000 bytes).
After 700 ms of trailing silence by default, flush the tail and send
audio_end. Core replies with done and the exact byte count. For example,
after one full batch and a final 320 bytes the exchange ends with

```json
{"type":"audio_end","session_id":"0123456789abcdef0123456789abcdef"}
{"type":"done","session_id":"0123456789abcdef0123456789abcdef","audio_bytes":1920}
```

Voice requires the matching acknowledgement before the silent mock reply
and follow-up. No TTS is negotiated in M5. A future TTS capability can add
`tts_start`, binary PCM, `tts_end` and `playback_done` before `done`.

## M6.1 · Manual transcription

The Mac trial adds `"speech":"whisper"` to both `hello` and `ready`.
Core requires a local `whisper-cli` and a model at `VENUS_WHISPER_MODEL`.
Without this handshake, a normal PCM connection stays count-only. Voice
checks the handshake before opening the microphone.

The trial sends one `wake` and `audio_start` with reason `manual`, using
the same session ID and PCM format as above. No wake model or follow-up
is involved. Only a complete `audio_end` can start recognition.
Core pipes a mono WAV to the local recognizer. On success `done` also
includes a `transcript` string. Voice checks the ID and byte count before
displaying it. Recognition errors produce `cancel` with reason `no_speech`,
`timeout` (25 seconds) or `recognition_failed`. Voice closes the socket
after the result. Cancellation, mute or disconnect abandons the turn.
Voice never replays a turn. On Mac, Core can fall back to CPU if the
accelerated local process fails within the recognition deadline. Audio
stays in bounded memory and Core logs counts only.

### M6.1c · Automatic speech endpoint

`--auto` uses the same Whisper handshake once per Enter press. Voice waits
for confirmed speech before sending any turn events or PCM. It includes
the onset window and configured pre-roll, flushes the last batch at the
silence threshold, closes the mic and sends `audio_end`. Silence before
onset closes the connection without a turn. The speech limit and capture
failures cancel an active turn without transcribing a clipped command.

## M6.2 · Foreground text conversations

The foreground Core trial uses a private loopback listener, a random Voice
token and a dedicated text handshake on `/ws/voice`. The trial accepts only
JSON text frames (4096 bytes). Voice sends
`{"type":"hello","version":1,"capabilities":["text"]}` and expects
`{"type":"ready","version":1,"capabilities":["text"]}`. Idle time, wake
detection, microphone audio and Whisper inference stay on the Pi.

The three-second hello deadline ends at the text handshake. Once ready,
each Voice ping or application message refreshes a 12-second read deadline.
This allows a quiet wake window and a pending model request to outlast the
handshake. Provider requests have their own 15-second timeout.

```json
{"type":"ask","session_id":"0123456789abcdef0123456789abcdef","reason":"wake_word","text":"What is the capital of Japan?"}
{"type":"done","session_id":"0123456789abcdef0123456789abcdef","answer":"Tokyo."}
{"type":"reset"}
```

Only a completed, nonempty local transcript can open a request. Each turn
uses a fresh ID. One request at a time. Core starts over on `wake_word` and
accepts `follow_up` after a successful reply on this connection. Core sends
the latest four successful pairs and the current question to Gemini.
Voice opens the follow-up window after printing the matching answer.
Expiry, cancellation, gaps and disabled follow-up clear history via `reset`.
Core discards history when the socket closes. A failed request returns
`cancel` with the matching ID and a short error code. Voice drops stale
results and stops on disconnect. No automatic retries or device actions.

### Spoken replies

Voice asks for speech with `"capabilities":["text","tts"]`. Core answers with
the same list, or `["text"]` when it has no speech key. With speech, `done`
gains `"speech":true` and Core then sends the answer as binary mono S16_LE PCM
at 16 kHz, up to 3200 bytes each, and one closing message.

```json
{"type":"done","session_id":"0123456789abcdef0123456789abcdef","answer":"Tokyo.","speech":true}
{"type":"tts_end","session_id":"0123456789abcdef0123456789abcdef"}
```

`tts_end` always follows. A `reason` means the audio is missing or cut short.
The answer text arrives first, so a speech failure never loses it. Voice opens
follow-up when playback finishes. A `reset` or new `ask` during speech stops it.
Voice drops audio for a turn it has already cancelled. When playback ends, Voice
sends `{"type":"played","session_id":"…"}`, so the page can show that it is listening again.

### Getting the voice ready

Voice sends `{"type":"heard","session_id":"…"}` when a question ends, before it is
turned into words. Core then connects to ElevenLabs without sending anything, and hangs
up after 15 seconds if no answer needs it. No `ask` has to follow. A Core from before
this closes the connection, so update Core first.

## The running Core

The normal Core takes this same text connection on `/ws/voice`, chosen by the
hello. It answers each `ask` like a question typed on the page, so replies can use
the board, devices, timers and live answers. Four things differ from the trial.

- Everyone shares one conversation. A `wake_word` or `reset` doesn't clear it, and
  a `follow_up` needs no earlier answer.
- A problem arrives as `done` with a sentence to say. `cancel` is only for an empty
  or overlong question.
- `done` has no `speech` when the reply went only on the board.
- An answer can take 65 seconds, so Voice waits 70. `answer` holds at most 3000
  bytes, while the audio has all of it.

### Listening live

Voice adds `"listen"` to its capabilities, last, and Core answers with it when a speech
service can hear requests as they are spoken. Only then does Voice send sound, and only
after a wake or in the follow-up window.

1. `{"type":"listen","session_id":"…"}` starts a request. Binary messages follow, each 1024
   bytes of mono S16_LE PCM at 16 kHz (32 ms) and one byte for how likely it is a voice,
   from 0 to 100. 255 means unknown.
2. Core can send `{"type":"judge","session_id":"…"}` at a pause. Voice answers
   `{"type":"sound","session_id":"…","score":0.97}` from Smart Turn, or `-1` without one.
3. Core ends it with `{"type":"listened","session_id":"…","text":"…","ago":480}`. `ago` is
   the quiet so far, in ms. Empty `text` means nobody said anything. With a `reason`, Core
   couldn't listen, and Voice gives all of the sound to Whisper.

Voice then sends `ask` with the text as usual. `{"type":"listen_end","session_id":"…"}` stops
a request early. Voice sends it when a request is cancelled, or after 6 quiet seconds without
an answer, when Whisper takes over. A Core from before this closes the connection, so update Core first.

### Ringing timers

Voice adds `"ring"` to its capabilities to hear about finished timers. The
running Core repeats it in `ready`. The trial Core never does. Core then sends
`{"type":"ringing","on":true}` when a timer finishes, and `false` when the last
one is stopped or has rung for two minutes. It sends this only between turns, and
before the `done` of the turn that stopped it. After a reconnect, Voice assumes
nothing is ringing until told. Voice makes the sound itself, only while waiting
for a wake. A Core from before this rejects the hello, so update Core first.

## Cancellation and recovery

Either peer can send `{"type":"cancel","session_id":"0123456789abcdef0123456789abcdef","reason":"stop"}`.
Voice drops pending audio and ignores late replies. Core acknowledges a
Voice cancellation with `cancelled` and the same ID. An ordered cancellation
ends the stream. Core rejects binary data outside a stream, overlapping
starts, malformed messages and wrong IDs by closing the socket.

Voice bounds pending output to 64 messages. Overflow, stalled writes and
connection loss discard the connection and turn. Reconnect with capped
backoff and jitter, repeat hello, clear history and require a fresh wake.
Never replay audio. Core limits hello to 3 seconds, inactivity to 12 seconds,
waiting for speech to 65 seconds and streaming to 25 seconds.

The optional `core_link.py --check --reconnect` probe sends `audio_end`
without an open turn. It expects WebSocket close code 1008 (policy
violation), a new handshake, then a synthetic turn and cancellation.

Keep diagnostics separate. A future authorized live monitor needs a visible
indicator, timeout and immediate shutdown on activation, mute or disconnect.
Never route monitoring to STT or log audio, transcripts, tokens or provider
response bodies.
