# Voice protocol v1 proposal

M0–M1 has no socket or microphone client. These examples describe a future
connection. Each JSON line represents one WebSocket text message.

## Connection

Voice initiates a persistent connection to `ws://127.0.0.1:18100/ws/voice`.
Use a service credential in the upgrade's Authorization header, separate from
browser authentication. Reject unauthorized upgrades. Keep development on
loopback or inside an SSH tunnel. Require protected transport off-host.

Voice sends the first message and waits for Core to accept the version.

```json
{"type":"hello","version":1,"capabilities":["pcm","tts"],"muted":false,"available":true}
{"type":"ready","version":1,"capabilities":["pcm","tts"]}
```

Reject incompatible versions or missing PCM support and close. Use WebSocket
ping/pong for liveness. While idle, send only heartbeats and state changes
such as `{"type":"state","muted":true,"available":true}`. Send **zero audio**
to Core or cloud providers while idle.

## One turn

Voice generates a fresh opaque session ID per activation. Every turn control
carries that ID. Example Voice → Core sequence before the first binary message

```json
{"type":"wake","session_id":"s1","reason":"wake_word"}
{"type":"audio_start","session_id":"s1","reason":"wake_word","format":"S16_LE","rate_hz":16000,"channels":1}
```

- Voice captures interleaved stereo once and selects one configurable channel
  for wake detection and speech capture. Keep up to 3 seconds of mono history
  in RAM (96,000 bytes).
  Include about 300 ms of pre-roll on activation. Keep networking and inference
  outside the capture callback.
- Send raw mono PCM in binary messages without WAV headers. Each 10 ms window
  contains 160 signed little-endian samples (320 bytes). Group five windows
  into 50 ms (1,600 bytes). Allow a shorter final message of whole samples.
  See the [synthetic batch](../voice/tests/test_pcm.py).
- After local end-of-speech (initially 700 ms of silence), send
  `{"type":"audio_end","session_id":"s1"}`. Bound no-speech time and cap
  capture at 20 seconds. Cancel on timeout. Ending upload leaves the turn
  open for a reply.

If both peers negotiated TTS, Core may send the following control, binary
PCM using the same limits, then the second control.

```json
{"type":"tts_start","session_id":"s1","format":"S16_LE","rate_hz":16000,"channels":1}
{"type":"tts_end","session_id":"s1"}
```

Voice adapts PCM to its playback route and sends
`{"type":"playback_done","session_id":"s1"}` only after playback drains.
Core sends `{"type":"done","session_id":"s1"}` to finish the turn, including
when there is no speech reply.

## Cancellation and limits

- Allow one turn and one stream per direction. Serialize writes. Binary
  messages belong to the open stream in their direction. Reject unexpected
  binary data, odd byte counts, oversized messages and overlapping starts.
- Either peer can send `{"type":"cancel","session_id":"s1","reason":"stop"}`.
  Stop playback and outstanding provider work, discard queued audio and ignore
  late replies. Drain and discard any in-flight cancelled stream data until
  the next valid start. Never reuse the ID.
- Bound queues and set read, write and turn deadlines. Cancel on command
  overrun. Close on framing or synchronization errors. Disconnect cancels
  the turn. Reconnect with capped exponential backoff and jitter, repeat the
  handshake and never replay buffered commands.
- Mute immediately cancels the turn and monitoring, clears history and
  suppresses uploads. Report the state change even if already idle.
- Keep diagnostics separate. A meter carries levels only. Live listening
  requires explicit authorization, origin checks, a visible indicator and a
  time limit. Stop on mute, disconnect or activation. Drop slow diagnostics.
  Never route monitoring to STT or log audio, transcripts, tokens or provider
  response bodies.
