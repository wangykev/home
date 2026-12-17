# Venus · Offline Core and Voice

Core serves a read-only status page and a liveness check. Voice is an offline
format example. Device status is a fixed mock. Neither program contacts
hardware, providers or home services. The [Voice protocol](docs/voice-v1.md)
is a proposal only.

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
