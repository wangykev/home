# Venus · M0–M1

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
