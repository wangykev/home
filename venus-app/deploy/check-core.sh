#!/usr/bin/env bash
# Read-only by default. Pass --update to request exactly one manual check.
set -euo pipefail
source /etc/venus/venus.env
check() {
    systemctl is-active --quiet venus-core.service
    for unit in venus-voice.service venus-update.timer; do
        if systemctl is-enabled --quiet "$unit" || systemctl is-active --quiet "$unit"; then
            echo "Expected $unit to be disabled and inactive" >&2
            exit 1
        fi
    done
    pid=$(systemctl show -p MainPID --value venus-core.service)
    release=$(readlink "$VENUS_ROOT/current")
    version=$(curl --noproxy '*' --max-time 5 -fsS "http://$VENUS_LISTEN_ADDR/health" |
        /usr/bin/python3 -I -c 'import json,sys
data=json.load(sys.stdin)
with open(sys.argv[1]) as source: expected=json.load(source)["version"]
if data.get("status")!="ok" or data.get("version")!=expected: sys.exit("Core version mismatch")
print(expected)' "$release/manifest.json")
    echo "Healthy $version at $VENUS_LISTEN_ADDR (PID $pid). Voice and timer disabled."
}
check
if [[ ${1:-} == --update ]]; then
    before=$pid
    previous=$release
    systemctl start venus-update.service
    check
    if [[ $previous == "$release" ]]; then
        [[ $before == "$pid" ]] || { echo "Unexpected restart" >&2; exit 1; }
        echo "PASS: unchanged release, same PID."
    else
        [[ $before != "$pid" ]] || { echo "Core did not restart" >&2; exit 1; }
        echo "PASS: new release activated and healthy."
    fi
fi
