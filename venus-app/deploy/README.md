# Venus on the Pi

Core starts at boot. Voice stays disabled.

GitHub Actions tests Venus changes on `main` and publishes a release when
the checks pass. About every two minutes, the Pi checks for a newer version.
It verifies the download, starts the new Core and checks its health and
version. If startup fails, it restarts the previous release.

**Normal state** — Core and the timer are active. The updater is inactive
between checks. If Core is already current, it keeps running without a restart.

## Commands to run on the Pi

| Task | Command |
| --- | --- |
| Check health and version | `curl -fsS http://127.0.0.1:8100/health` |
| Check Core status | `systemctl status venus-core --no-pager` |
| Follow Core logs | `sudo journalctl -fu venus-core` (Ctrl+C to exit) |
| Restart Core | `sudo systemctl restart venus-core` |
| See the last and next checks | `systemctl list-timers venus-update.timer` |
| Check for updates now | `sudo systemctl start venus-update.service` |
| Read recent update logs | `sudo journalctl -u venus-update.service -n 30 --no-pager` |
| Pause automatic updates | `sudo systemctl disable --now venus-update.timer` |
| Resume automatic updates | `sudo systemctl enable --now venus-update.timer` |

See the [installation guide](../docs/core-install.md) for setup and recovery.
