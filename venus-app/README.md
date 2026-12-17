# Venus · Offline Core and Voice

Core serves a read-only status page and a liveness check. Voice is an offline
format example. Device status is a fixed mock. Neither program contacts
hardware, providers or home services. The [Voice protocol](docs/voice-v1.md)
is a proposal only.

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
3.11+ and Go. The build uses the current Git commit as the Core version,
so start with clean Core and Voice sources. Each run gets a new directory.

```sh
mkdir -p build
out=$(mktemp -d "$PWD/build/check.XXXXXXXX")
python3 deploy/release.py "$out/venus-arm64"
python3 deploy/test_update.py -v
```

The Linux ARM64 directory includes the embedded Core executable, Voice
entry point, project metadata, lockfile and a SHA-256 manifest. The builder
checks the ELF header and verifies the file list and digests. The manifest
digest comes from the local build. Authenticating remote releases still
requires a trusted source and verified provenance.

The rehearsal uses separate native builds in a temporary directory. It
starts Core on loopback, switches the whole bundle from v1 to v2, tries a
v3 with a mismatched health version, and checks v2 again after rollback.
It also checks that modified files are rejected before launch. Voice only
runs its offline entry point. No microphone, service manager or Pi is needed.

The [CI workflow](../.github/workflows/venus.yml) runs these checks and
the Core and Voice suites for changes to Core, Voice, deployment tooling
or the workflow itself. It has read-only repository access. Publishing,
unattended Pi updates and service restarts remain out of scope here.
