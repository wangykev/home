# Persistent Core on the Pi

This first install starts and enables only `venus-core.service`. The
updater is a manual oneshot. Voice has an offline entry point and no device
access. Its unit stays disabled behind an additional file condition.
`venus-update.timer` is installed disabled. Leave both disabled throughout
the checks below.

## Before installation

Use a reviewed local copy of the deployment files. Review the installer,
the four systemd units and the scripts in `deploy/` before granting sudo.
The operator needs SSH and sudo on an ARM64 Pi running systemd, Python
3.11+, curl, tar, findmnt, sha256sum and outbound HTTPS. The helper expects
a mounted ext4 volume with an existing writable `venus-dev/` directory.
It does not modify Home Assistant, Docker, the microphone or previous labs.

This is a **fresh install**. Existing Venus accounts, configuration, units
or an existing application root stop the installer. The installed files are

| Path | Owner and purpose |
| --- | --- |
| `<mount>/venus-app/releases/` | Verified runtime trees owned by `venus-update` |
| `<mount>/venus-app/current` | Atomic link to the last healthy tree |
| `<mount>/venus-app/data/`, `models/` | Reserved directories outside releases |
| `/usr/local/lib/venus/` | Administrator-managed updater, check command and pinned gh and uv executables |
| `/etc/venus/venus.env` | Root-managed paths and loopback listen address. Keep secrets elsewhere |
| `/etc/systemd/system/venus-*` | Reviewed units managed separately from release downloads |

Three separate system users share read access through `venus-runtime`.
They have no login shell, Docker membership or audio group access. Only the
updater can switch releases. The service runs the updater unprivileged.
The privileged unit commands check the volume and control only Core.

## Stage, install and check

From `venus-app/` on the Mac, substitute your SSH alias, mount path and
filesystem label. These examples use placeholders.

```sh
bash deploy/stage-install.sh my-pi /mnt/data TestStore
ssh -o ClearAllForwardings=yes my-pi
```

The helper prints SHA-256 values on both sides. Compare them, then use the
exact `cd` and install commands it prints. On the Pi the commands look like

```sh
cd /mnt/data/venus-dev/install.XXXXXXXX
bash install.sh /mnt/data TestStore
```

Run as the operator. The installer calls sudo for administrative steps.
It checks the volume, port, unit syntax, pinned tool checksums and a public
release before provisioning. An optional third install argument changes
the port from 8100. The persistent server only listens on 127.0.0.1.
First activation uses the manual updater to start a trial, confirm health
and persist the link. Only then does it enable Core for boot.

On the Pi, verify the baseline and request one manual check

```sh
sudo /usr/local/lib/venus/check-core.sh
curl -fsS http://127.0.0.1:8100/health
sudo /usr/local/lib/venus/check-core.sh --update
sudo journalctl -u venus-update.service -u venus-core.service -n 60 --no-pager
```

Without a newer release, expect `PASS: unchanged release, same PID.`
A successful oneshot becomes inactive. The status command checks that
Voice and the timer remain inactive and disabled. To view the page from
the Mac while retaining the development port, open another terminal

```sh
ssh -N -o ExitOnForwardFailure=yes -L 127.0.0.1:18101:127.0.0.1:8100 my-pi
```

Visit [the forwarded dashboard](http://127.0.0.1:18101/). Close the tunnel
with Ctrl+C. The Pi service continues running.

## Test the next version manually

1. Record the first version and PID. Wait for the next reviewed Venus
   release on main. The existing workflow includes changes under
   `venus-app/deploy/`. No new release is needed to install the baseline.
2. Confirm the Pi still serves the old version. Run
   `sudo /usr/local/lib/venus/check-core.sh --update` on the Pi.
   Expect `PASS: new release activated and healthy.` Check the version
   against the published Venus tag. A Core version change requires a
   restart even when the embedded site is unchanged.
3. Run the same command again. Confirm the healthy version and unchanged
   PID. After a separately planned reboot, run the read-only check again.

During a trial, Core uses a temporary candidate under `/run/venus-update`.
The persistent link moves only after the real service reports the expected
version twice under one PID. A failed trial restores the previous selection
and checks the restarted Core. A failed initial trial stops Core. A network
error before staging leaves Core alone. The rollback rehearsal in
`deploy/test-pi.sh` remains isolated from this installation.

## Troubleshooting

```sh
sudo systemctl status venus-update.service venus-core.service --no-pager
sudo journalctl -u venus-update.service -u venus-core.service -n 100 --no-pager
sudo systemctl is-enabled venus-core.service venus-voice.service venus-update.timer
```

The last command should print enabled, disabled, disabled. If installation
completed the daemon reload but first activation failed, correct the
reported fault, then run

```sh
sudo systemctl start venus-update.service &&
  sudo systemctl enable --now venus-core.service &&
  sudo /usr/local/lib/venus/check-core.sh
```

If setup stopped earlier, inspect the partial installation before retrying.
Do not delete an existing tree or bypass verification. To stop persistent
Core and disable it at boot, use `sudo systemctl disable --now venus-core.service`.
Release trees and staging files remain available for inspection.

Keep the timer off pending a real version transition, recovery and reboot
checks. Review main branch protections, disk retention and retry limits
before unattended use. Future always-on Voice needs its own readiness
check and coordinated session handling before it can be enabled.
