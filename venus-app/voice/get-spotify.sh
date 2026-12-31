#!/usr/bin/env bash
# Download Soloist, Spotify's own player without a window. Each build works for
# 90 days, so run this again when Venus says it is out of date. Spotify doesn't
# publish checksums. On Windows its signature is checked instead.
set -euo pipefail
cd "$(dirname "$0")/.."
mkdir -p build/spotify
cd build/spotify
case "$(uname -s)-$(uname -m)" in
    MINGW*-x86_64 | MSYS*-x86_64) name=soloist_release_windows_x86_64.zip ;;
    Darwin-arm64) name=soloist_release_osx_arm64.tar.gz ;;
    Linux-x86_64) name=soloist_release_x86_64.tar.gz ;;
    Linux-aarch64) name=soloist_release_arm64.tar.gz ;;
    Linux-armv7l) name=soloist_release_arm32.tar.gz ;;
    *) echo "Soloist has no program for this system." >&2; exit 1 ;;
esac
tmp=$(mktemp -d "new.XXXXXXXX")
trap 'rm -rf "$tmp"' EXIT
curl --fail --location --proto '=https' --retry 2 --output "$tmp/$name" "https://soloist-builds.spotifycdn.com/$name"
case $name in *.zip) unzip -oq "$tmp/$name" -d "$tmp" ;; *) tar xzf "$tmp/$name" -C "$tmp" ;; esac
if [ -f "$tmp/soloist.exe" ]; then
    signer=$(powershell -NoProfile -Command "\$s = Get-AuthenticodeSignature '$(cygpath -w "$tmp/soloist.exe")'; \"\$(\$s.Status) \$(\$s.SignerCertificate.Subject)\"")
    case $signer in "Valid CN=Spotify AB,"*) ;; *) echo "The download isn't signed by Spotify: $signer" >&2; exit 1 ;; esac
    mv -f "$tmp/soloist.exe" soloist.exe || { echo "Stop Venus first, then run this again." >&2; exit 1; }
    ./soloist.exe --version
else
    install -m 755 "$tmp/soloist" soloist
    ./soloist --version
fi
echo "Ready. The README has the steps for the keys."
