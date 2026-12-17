#!/usr/bin/env bash
# Fresh install only. Run as the operator, never via "sudo bash".
set -euo pipefail
umask 077
cd "$(dirname "$0")"
fail() { echo "$*" >&2; exit 1; }
[[ $# -ge 2 && $# -le 3 ]] || fail "Usage: bash install.sh MOUNT_PATH VOLUME_LABEL [PORT]"
mount=$1
label=$2
port=${3:-8100}
[[ $mount =~ ^/[a-zA-Z0-9_/-]+$ && $label =~ ^[a-zA-Z0-9_-]+$ ]] || fail "Invalid mount or label"
[[ $port =~ ^[1-9][0-9]{3,4}$ && $port -ge 1024 && $port -le 65535 ]] || fail "Invalid port"
root=$mount/venus-app
lib=/usr/local/lib/venus
etc=/etc/venus
units=(venus-core.service venus-voice.service venus-update.service venus-update.timer)

[[ $EUID != 0 && $(uname -m) = aarch64 && -d /run/systemd/system ]] ||
    fail "Expected an unprivileged user on a systemd ARM64 Pi"
[[ $(realpath -e "$mount") = "$mount" ]] || fail "Mount must be a canonical path"
check_mount() {
    [[ $(findmnt -nro LABEL -M "$mount") = "$label" && $(findmnt -nro FSTYPE -M "$mount") = ext4 ]] ||
        fail "Expected the configured ext4 volume"
}
check_mount
[[ $(df -BM --output=avail "$mount" | tail -1 | tr -dc 0-9) -gt 512 ]] || fail "Need 512 MiB free on the volume"
for path in "$root" "$lib" "$etc"; do
    [[ ! -e $path && ! -L $path ]] || fail "Existing path: $path. Refusing to overwrite an installation."
done
for unit in "${units[@]}"; do
    [[ $(systemctl show "$unit" -p LoadState --value) = not-found ]] || fail "Existing unit: $unit"
    [[ ! -L /etc/systemd/system/$unit ]] || fail "Existing unit link: $unit"
done
for account in venus-core venus-update venus-voice; do
    if getent passwd "$account" >/dev/null; then fail "Existing account: $account"; fi
done
if getent group venus-runtime >/dev/null; then fail "Existing group: venus-runtime"; fi
/usr/bin/python3 -I -c 'import socket,sys
if sys.version_info < (3, 11): sys.exit("Python 3.11+ required")
with socket.socket() as s: s.bind(("127.0.0.1", int(sys.argv[1])))' "$port"

# All downloads and rendering run as the operator. Privileged files are
# installed separately from the release tree and never updated by Core.
work=$(mktemp -d "$PWD/prepared.XXXXXXXX")
for unit in "${units[@]}"; do
    sed -e "s|@MOUNT@|$mount|g" -e "s|@LABEL@|$label|g" -e "s|@ROOT@|$root|g" \
        "systemd/$unit" > "$work/$unit"
done
systemd-analyze verify "$work"/*.service "$work"/*.timer
printf 'VENUS_ROOT=%s\nVENUS_LISTEN_ADDR=127.0.0.1:%s\n' "$root" "$port" > "$work/venus.env"

get_tool() {
    local name=$1 url=$2 digest=$3 member=$4
    curl --proto '=https' --proto-redir '=https' -fsSL --max-time 150 "$url" -o "$work/$name.tar.gz"
    echo "$digest  $work/$name.tar.gz" | sha256sum -c -
    tar -xOzf "$work/$name.tar.gz" "$member" > "$work/$name"
    chmod 700 "$work/$name"
    "$work/$name" --version
}
get_tool gh https://github.com/cli/cli/releases/download/v2.108.0/gh_2.108.0_linux_arm64.tar.gz \
    46bb1b078dc84ce817b6a14dc1eeb3e1d7c7e6c16f61a84b73ed8a2f4466df02 gh_2.108.0_linux_arm64/bin/gh
get_tool uv https://github.com/astral-sh/uv/releases/download/0.13.17/uv-aarch64-unknown-linux-gnu.tar.gz \
    2eefc2d3869caf3d37b709ac7c06b5edf41fedae286a0c0d98f62ee20f8980b4 uv-aarch64-unknown-linux-gnu/uv
PATH="$work:/usr/bin:/bin" /usr/bin/python3 -I updater.py check

echo "Installing Core on 127.0.0.1:$port in $root. Voice and timer stay disabled."
sudo -v
check_mount
sudo findmnt -n -M "$mount" -t ext4 -S "LABEL=$label"
sudo groupadd --system venus-runtime
for account in venus-core venus-voice venus-update; do
    sudo useradd --system --no-create-home --home-dir /nonexistent --shell /usr/sbin/nologin \
        --gid venus-runtime "$account"
done
sudo install -d -o root -g root -m 0755 "$lib" "$etc"
sudo install -m 0755 "$work/gh" "$work/uv" check-core.sh "$lib/"
sudo install -m 0644 service.py updater.py "$lib/"
sudo install -m 0644 "$work/venus.env" "$etc/"
sudo install -d -o venus-update -g venus-runtime -m 0750 "$root" "$root/releases"
sudo install -d -o venus-core -g venus-runtime -m 0700 "$root/data"
sudo install -d -o venus-voice -g venus-runtime -m 0700 "$root/models"
sudo install -m 0644 "$work"/*.service "$work"/*.timer /etc/systemd/system/
sudo systemctl daemon-reload
echo "Installed. First activation uses the same verified path as manual updates."
sudo systemctl start venus-update.service
sudo systemctl enable --now venus-core.service
sudo "$lib/check-core.sh"
