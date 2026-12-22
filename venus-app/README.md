# Venus · Offline Core and Voice

Core serves a read-only status page and a liveness check. Voice opens the
microphone only for an explicit foreground capture. The meters and session
test keep audio in RAM. Only the [V2 training collector](voice/training/v2/)
saves takes you accept. The [Voice protocol](docs/voice-v1.md) is a proposal only.

For permanent setup, follow the [Core-only Pi installation and manual update guide](docs/core-install.md).

## Mac

Start in `venus-app/` with Go 1.22+, Python 3.11+ and uv. The first Voice
test run may fetch locked test dependencies. Subsequent runs can use
`uv run --offline --locked python -m pytest` with the populated cache.

```sh
(cd voice && uv run --locked python -m pytest && uv run --locked python main.py)
(cd core && go test ./... && go vet ./...)
mkdir -p build
(cd core && CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -o ../build/venus-core .)
file build/venus-core
(cd core && go run .)
```

Open [the status page](http://127.0.0.1:18100/) or run in another terminal

```sh
curl -fsS http://127.0.0.1:18100/health
```

Expect `{"status":"ok","version":"dev"}`. This checks Core only. The page
shows a snapshot at request time. Stop the foreground server with Ctrl+C.

Unset or empty `VENUS_LISTEN_ADDR` uses `127.0.0.1:18100`. The server has
no authentication. Keep it on loopback. To change the port and version

```sh
(cd core && VENUS_LISTEN_ADDR=127.0.0.1:18101 go run -ldflags '-X main.version=m1' .)
```

## M3 · Pi microphone test

Use an isolated copy of `voice/` on the Pi. Leave the Voice service disabled.
From that directory, run the offline checks first, then start a ten-second
capture when the room is ready. Speak briefly after a few quiet seconds.

```sh
export PATH="$HOME/.local/bin:$PATH"
uv run --locked python -m pytest -q
arecord -l
uv run --locked python main.py --capture 10
```

Expect 100 frames per second and a higher peak when speaking. The count
should end at `frames=1000 history=300/300`. A peak of 0 means digital
silence. Repeated peaks near 32768 may indicate clipping. Ctrl+C stops
early. The history is cleared on exit or a capture interruption.

The default device is `hw:CARD=Array,DEV=0`. Use `--channel right` to test
the second channel, or `--device default` for a configured ALSA route.
Each run uses one `arecord` process from `alsa-utils`. Voice retries a lost
stream twice and stops on a stalled read.

`CaptureBuffer.feed()` converts interleaved 16 kHz stereo S16_LE reads into
10 ms mono frames (160 samples, 320 bytes). Consume the iterator before
calling `snapshot()` for up to three seconds in chronological order
(300 frames, 96,000 bytes of PCM). There is no wake detection or networking.

## M4.1 · WebRTC speech meter

The foreground meter uses the same capture stream as M3. On the Mac,
substitute your SSH alias, mount path and volume label. This copies only
the test files to a fresh development folder. No Git operations are needed.

```sh
bash voice/stage-test.sh my-pi /mnt/data TestStore
ssh -o ClearAllForwardings=yes my-pi
```

On the Pi, use the printed `cd` command. Run the tests and preview first.
Only the final command opens the microphone.

```sh
export PATH="$HOME/.local/bin:$PATH"
export UV_LINK_MODE=copy
uv run --locked python -m pytest -q
uv run --locked python meter.py --check-config
uv run --locked python meter.py --seconds 20
```

Move around quietly first. Then speak twice with two seconds of quiet
between phrases. A clean 20-second run reports 2,000 frames and zero gaps.

- The bar shows RMS level in dBFS. `VAD` counts 10 ms frames WebRTC flags
  as speech. `pass` counts frames that also cleared the level threshold.
- `SPEECH` starts when 180 ms out of the last 230 ms qualify. The default
  floor is −40 dBFS at WebRTC mode 3. The floor drops by 6 dB during speech
  to keep softer syllables.
- Short gaps show `PAUSE`. After 700 ms without qualifying speech, `END`
  marks a completed stretch. Speech still active at timeout has no end event.

Copy [voice.example.yaml](voice/voice.example.yaml) to `voice.local.yaml`
beside `meter.py` to customize the ALSA input, VAD or ring colors. Keep
`#RRGGBB` values quoted. Use `--config PATH` for another file. Try
`--start-ms 250` to reject longer movement sounds or `--min-dbfs -46` for
quieter speech. These flags last one run. The terminal previews the palette.
`meter.py` leaves the physical ring, wake phrase and follow-up inactive.

The meter and its locked dependencies are development tools. Production
releases keep their existing offline install and Voice remains disabled.

## M4.2a · Train “Hey Venus”

Upload just [hey_venus.ipynb](voice/training/hey_venus.ipynb) to
[Google Colab](https://colab.research.google.com/). Choose a GPU if available.
Leave **FULL** unchecked and run all cells. Listen to the three previews.
After **SMOKE PASS**, check **FULL** and run steps 5–7 in order.

Save `hey_venus.zip` before the session ends. From `venus-app/` on the Mac,
extract it into a fresh ignored directory for later Pi testing.

```sh
mkdir -p voice/models
candidate=$(mktemp -d voice/models/hey_venus.XXXXXXXX)
unzip -n ~/Downloads/hey_venus.zip -d "$candidate" && cat "$candidate/report.json"
```

Each test count shows triggers and total clips. Look for many target hits
and few triggers on confusers or other sounds. Room accuracy is still unknown.
The notebook trains a candidate only. Keep the ZIP and extracted files private.

## M4.2b · Hey Venus confidence meter

The foreground meter uses the same 10 ms mono stream as the speech meter.
It checks every frame independently of the speech settings. No commands,
LEDs, recordings or network traffic result from a wake.

On the Mac, keep the selected `hey_venus.json` and `hey_venus.tflite` together
in `voice/models/`. If choosing a new candidate, copy those two files from
the extraction directory above and update `wake.sha256` and `wake.threshold`
in `voice.example.yaml` from its report. The model path is relative to the YAML.
Only `--wake` includes this pair in a fresh Pi test directory.

```sh
bash voice/stage-test.sh my-pi /mnt/data TestStore --wake
ssh -o ClearAllForwardings=yes my-pi
```

Run the printed `cd` command on the Pi, then check the model with the mic off.

```sh
export PATH="$HOME/.local/bin:$PATH" UV_LINK_MODE=copy
uv run --locked python -m pytest -q
uv run --locked python wake.py --check-config
```

When ready, open the mic for a bounded run. Ctrl+C stops early.

```sh
uv run --locked python wake.py --seconds 30
```

Say “Hey Venus” three times alone, then twice followed immediately by a
request. Leave at least three seconds between attempts. Try a separate
run with movement, “Venus” and “Hey Vanessa”. Aim for five wakes in the
first run and zero in the second, with 3,000 frames and no gaps each.

The meter shows the smoothed score, threshold and one-second peak (`1s`).
A crossing above 0.95 prints `WAKE`. A new trigger needs another crossing
after the two-second cooldown. Tune `wake.cooldown_ms` in YAML. For a
one-run comparison with the original cutoff, append `--threshold 0.98`.
The captured audio stays in RAM. The installed Voice service is unchanged.

For missed wakes in a noisy room, run `uv run --locked python wake.py --compare`.
This opens one stereo stream for 35 seconds. Leave the first five seconds for
room noise. Say each prompted phrase once when it appears. Each channel has
its own detector. Each row reports the highest wake score, average RMS level,
full-scale sample count and wakes for that five-second window. Repeat from
the same position in a quieter room. The comparison leaves the selected
channel and cutoff unchanged. The example YAML selects the right channel
for wake detection, speech metering and conversation capture. The standalone
`main.py` capture test still needs `--channel right` to match.

## M4.3 · Foreground conversation test

Use the M4.2b transfer above with `--wake` to get a fresh Pi test folder.
From that folder, run the tests and check the settings. Only the last
command opens the microphone. Ctrl+C stops early.

```sh
export PATH="$HOME/.local/bin:$PATH" UV_LINK_MODE=copy
uv run --locked python -m pytest -q
uv run --locked python session.py --check-config
uv run --locked python session.py --seconds 40
```

1. Say “Hey Venus, turn the lights on” without pausing. Look for
   `LISTENING → CAPTURING`. After 700 ms of quiet, the test reports
   the audio duration and drops the captured bytes.
2. Wait through `THINKING` (0.5 s) and `SPEAKING` (1 s). Both are silent
   simulations. No calls go to Core, the speaker, LEDs or devices.
3. At `FOLLOW_UP`, say “Turn them off” without the wake phrase. Each
   completed reply opens another eight-second window. Once it expires,
   ordinary speech should leave Venus in `IDLE`.
4. Say “Hey Venus” alone. Expect `LISTENING`, then `IDLE` after five
   seconds without speech. A clean 40-second run has 4,000 frames and zero gaps.

For a quick limit test, run `uv run --locked python session.py --seconds 15 --max-speech-seconds 3 --follow-up-seconds 0`.
Wake Venus and talk continuously for four seconds. Expect `IDLE` with
`capture limit` and no reply. A new wake and short request should return
directly to idle after the mock reply.

Tune `conversation` in `voice.local.yaml` beside the example. The 20-second
cap includes the speech onset window, up to 300 ms of extra history and
trailing silence. Pre-roll can include the tail of “Hey Venus”. Only audio
after detection votes for speech. A capture gap drops the turn and requires
a fresh wake. Set `follow_up_seconds` to zero to require a wake every time.

## M4.3a · Collect real wake phrase examples

Follow the [V2 collection guide](voice/training/v2/README.md) to stage the
collector with `--training`. You can save and stop after any take, move the Pi
and resume a partially completed category. The tool never uploads recordings.

## M4.4 · ReSpeaker ring

Use the M4.2b `--wake` transfer for a fresh Pi folder. It includes V1 and
leaves the V2 recordings alone. In that folder, check the ring with the mic off.

```sh
export PATH="$HOME/.local/bin:$PATH" UV_LINK_MODE=copy
uv run --locked python -m pytest -q
uv run --locked python ring.py --probe
uv run --locked python ring.py --demo
```

The probe only reads. The demo shows each `ring.colors` entry for two seconds.
Compare the LEDs with the terminal. It checks the settings reported by the
array, including restoration of the original effect and color. Red and amber
are previews only. The demo doesn't mute the microphone or simulate a fault.

Exit the collector before opening the mic. Run one ring test at a time.

```sh
uv run --locked python session.py --seconds 40 --ring
```

Say “Hey Venus”, pause briefly, then ask a question. Expect blue on wake,
deeper blue during speech, then purple and green breathing effects for the
silent mock reply. Light blue means you have eight seconds to speak again.
Try one follow-up, then let the window expire. The ring should go dark at
idle. Test normal exit or Ctrl+C and look for `Previous LED settings restored`.
Without `--ring`, the session stays terminal-only.

Thinking and speaking share one smooth brightness cycle. Voice blends the
colors over 150 ms and sends up to 50 RGB updates per second while fading.
To slow the cycle down, copy `voice.example.yaml` to `voice.local.yaml` in
the test folder and raise `ring.breath_ms` from 1500 to 2400. Raise
`ring.breath_min_percent` from 20 to 35 for a gentler dip, or use 100
for steady brightness. Run `ring.py --demo` again to preview the change.

The [ReSpeaker USB commands](https://github.com/respeaker/reSpeaker_XVF3800_USB_4MIC_ARRAY/blob/master/python_control/xvf_host.py)
used here are limited to `LED_EFFECT` and `LED_COLOR` on one `2886:001a` array.
If the probe fails, check `lsusb -d 2886:001a` and the permissions on the
USB path printed by the tool. Keep Python unprivileged. A startup failure
stops before capture. During capture a failed LED update leaves the terminal
running. Unplugging the array can prevent restoration.

## Pi foreground smoke test

Use a fresh, isolated development directory on the Pi. Copy only the
Linux ARM64 `build/venus-core` executable and, for Voice, `voice/main.py`,
`voice/pyproject.toml`, `voice/uv.lock` and `voice/tests/test_pcm.py` with
their paths under `voice/`. The page is embedded. Leave the Mac virtual
environment behind.

Run from that directory on the Pi. The Voice entry point only needs Python.
The optional pytest run uses a separate Pi environment.

```sh
python3 voice/main.py
export PATH="$HOME/.local/bin:$PATH"
(cd voice && uv run --locked python -m pytest)
VENUS_LISTEN_ADDR=127.0.0.1:18100 ./venus-core
```

From another Pi shell, check both routes, then stop Core with Ctrl+C in
the first shell.

```sh
curl -fsS http://127.0.0.1:18100/health
curl -fsS http://127.0.0.1:18100/ | grep 'Venus Core'
```

## M2 · Local release rehearsal

Run from `venus-app/` on a Mac or Linux development machine with Python
3.11+, uv and Go. The build uses the current Git commit as the Core version,
so start with clean Core and Voice sources. Each run gets a new directory.

```sh
mkdir -p build
out=$(mktemp -d "$PWD/build/check.XXXXXXXX")
python3 deploy/release.py "$out/venus-arm64"
python3 -m unittest discover -s deploy -v
```

The Linux ARM64 directory includes the embedded Core executable, Voice
entry point, project metadata, lockfile and a SHA-256 manifest. The builder
checks the ELF header and verifies the file list and digests. The manifest
digest comes from the local build. Authenticating remote releases still
requires a trusted source and verified provenance.

The rehearsal uses separate native builds in a temporary directory. It
starts Core on loopback, switches the whole bundle from v1 to v2, tries a
v3 with a mismatched health version, and checks v2 again after rollback.
It also checks that modified files are rejected before launch. The Voice
probe checks its Python environment and compiles the entry point without
executing it. No microphone, service manager or Pi is needed.

To test packaging locally, add `--version venus-v0.1.0` to the builder
command above with a fresh output directory. This writes the archive next
to the runtime directory. It does not create a Git tag or contact GitHub.

## GitHub releases

[Venus checks](../.github/workflows/venus.yml) runs on pull requests and
pushes to `venus-app` or `main` that change Core, Voice, deployment tooling
or the workflow. Only a successful push run on `wangykev/home`'s `main`
can publish. A direct push to that branch also qualifies. Protect `main`
with review requirements before relying on it for distribution. Avoid
requiring a path-filtered check on unrelated changes.

The version is `venus-v0.1.N`, where N is the workflow run number. Gaps
are expected because PRs and branch builds also consume numbers. The tag,
Core health version and manifest version agree. The manifest also names
the full source commit. The workflow requests that GitHub leave the shared
repository's Latest designation alone. Select releases by the Venus prefix.

### First release

1. In **Settings → Actions → General**, check that the repository allows
   `actions/checkout`, `astral-sh/setup-uv`, `actions/upload-artifact`,
   `actions/download-artifact` and `actions/attest`. Keep default workflow
   permissions read-only. The separate release job requests only contents,
   attestations and OIDC token write access. No custom secrets are needed.
2. Push the branch and open a PR into `main`. Confirm that **check** passes
   and **release** is skipped. Review the workflow before merging.
3. After merging, open the **Venus checks** run for the push to `main`.
   It transfers the tested archive by artifact ID, verifies its SHA-256,
   creates and checks a GitHub provenance attestation, then publishes the
   release at that exact commit. It refuses to replace an existing tag.
4. Under **Releases**, look for the matching Venus tag, a Linux ARM64
   `.tar.gz` and `SHA256SUMS`. GitHub's automatic source archives contain
   the whole repository. Use the explicit runtime archive for Venus.
   Publishing leaves Pi services unchanged.

### Verify a download on macOS

Use a current authenticated [GitHub CLI](https://cli.github.com/).
Copy the actual tag from Releases and the full 40-character commit SHA
from the successful main run. Replace both example values below.

```sh
(
  set -eu
  tag=venus-v0.1.12
  commit=REPLACE_WITH_MAIN_COMMIT_SHA
  repo=wangykev/home
  file="$tag-linux-arm64.tar.gz"
  dir=$(mktemp -d)
  cd "$dir"
  gh release download "$tag" --repo "$repo" -p "$file" -p SHA256SUMS
  gh attestation verify "$file" --repo "$repo" --deny-self-hosted-runners \
    --signer-workflow "$repo/.github/workflows/venus.yml" \
    --source-ref refs/heads/main --source-digest "$commit"
  test "$(shasum -a 256 "$file")" = "$(cat SHA256SUMS)"
  tar -xOzf "$file" manifest.json
  echo "Verified download in $dir"
)
```

If verification fails, stop before installing. A checksum alone cannot
establish who built a release. For details, see the
[verification flags](https://cli.github.com/manual/gh_attestation_verify)
and [GitHub attestation requirements](https://docs.github.com/en/actions/how-tos/secure-your-work/use-artifact-attestations/use-artifact-attestations).

## One-shot Pi updater rehearsal

The [updater](deploy/updater.py) is a development tool. It does not register
a timer, restart services, listen on a LAN address or replace itself. Run
the [test helper](deploy/test-pi.sh) from the Mac with the checkout's
`venus-app/` as your working directory. Supply the SSH alias, mount path
and filesystem label for your machine. For example, with placeholder values

```sh
bash deploy/test-pi.sh my-pi /mnt/data TestStore
```

Use an unprivileged account on a Linux ARM64 Pi with Python 3.11+, uv,
curl, tar, findmnt and outbound HTTPS. The helper checks the mounted ext4
volume and requires its existing writable `venus-dev/` directory. It copies
only the updater over SSH. It downloads a checksum-pinned GitHub CLI into
a new private `rehearsal.XXXXXXXX` folder there. No GitHub login is needed.
Use local configuration for paths and SSH aliases.

1. **First apply** selects the highest stable numeric `venus-vX.Y.Z` release.
   It checks SHA-256 and GitHub provenance against the expected repository,
   workflow, main ref and commit before unpacking. Only known ordinary
   files are accepted. The manifest, file hashes and ARM64 header must match.
2. **Activation** prepares a locked, offline Voice environment at the final
   path. It switches the test root's `current` symlink atomically. A temporary
   loopback Core must report the expected version and health. The probe
   terminates that process on exit. Voice does not run a capture loop.
3. **Repeated apply** checks the same version without downloading the
   archive again. A downgrade or different commit for that tag fails.
4. **Rollback drill** stages a second verified copy and intentionally
   expects an incorrect version. It must restore the original symlink and
   pass the original health check. Look for the final `PASS` line.

Keep the printed paths. All test releases and the CLI stay in that lab
for inspection. Each helper invocation creates a separate lab. A failed
first probe removes the new link. An ordinary failed update restores the
previous link and exits with an error. If interrupted by power loss, inspect
the lab or start a fresh one. There is no boot recovery or unattended
activation in this milestone.

For another manual run in the same lab, SSH to the Pi and change into
the printed rehearsal directory first. Substitute the original volume label
and the exact printed updater root below.

```sh
export PATH="$PWD:$HOME/.local/bin:$PATH"
export VENUS_STORAGE_LABEL=TestStore
root=/mnt/data/venus-dev/rehearsal.XXXXXXXX/update.XXXXXXXX
python3 -I updater.py check
python3 -I updater.py apply "$root"
python3 -I updater.py test-rollback "$root"
readlink "$root/current"
cat "$root/current/manifest.json"
```

`check` only verifies a temporary download. The other commands require the
private test root on the expected volume. Never point them at production.
If a signature, mount or integrity check fails, investigate before retrying.
