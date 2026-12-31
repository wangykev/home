#!/usr/bin/env bash
# Download Pocket TTS, a free AI voice that runs on this computer, and its
# English model. About 450 MB. VENUS_LOCAL_VOICE picks another built-in voice.
set -euo pipefail
cd "$(dirname "$0")/.."
mkdir -p build/speech
cd build/speech
release=https://github.com/kyutai-labs/pocket-tts/releases/download/v4.0.2
case "$(uname -s)-$(uname -m)" in
    MINGW*-x86_64 | MSYS*-x86_64) name=pocket-tts-4.0.1-x86_64-pc-windows-msvc.zip
        sha=db301fa2fc146f9e7c05a2e14338ff7080cd0a6fd0611a7e80d3915f33726623 ;;
    Darwin-arm64) name=pocket-tts-4.0.1-aarch64-apple-darwin.tar.gz
        sha=49136e651701f95d086f34de2c92e3708df884bd5c9607f3f56bfef786c77ba2 ;;
    Darwin-x86_64) name=pocket-tts-4.0.1-x86_64-apple-darwin.tar.gz
        sha=b981df4ecf249652e045f746dd025d5412c5e58aa18c50e3a936b5d1e50a4a6b ;;
    Linux-x86_64) name=pocket-tts-4.0.1-x86_64-unknown-linux-gnu.tar.gz
        sha=f89e1d3c85d5290796eb732407f3ef563243504f01473caf2c8640e5402ba79f ;;
    Linux-aarch64) name=pocket-tts-4.0.1-aarch64-unknown-linux-gnu.tar.gz
        sha=ca370c546733156a4eefddab9755f0e10579f899cd43eafd966335b786f5445a ;;
    *) echo "Pocket TTS has no program for this system." >&2; exit 1 ;;
esac
# Only one of the two names exists on each system.
find_program() { find . -path './pocket-tts*/pocket-tts' -type f -o -path './pocket-tts*/pocket-tts.exe' -type f; }
if [[ -z $(find_program) ]]; then
    tmp=$(mktemp "$name.XXXXXXXX")
    trap 'rm -f "$tmp"' EXIT
    curl --fail --location --proto '=https' --retry 2 --output "$tmp" "$release/$name"
    printf '%s  %s\n' "$sha" "$tmp" | shasum -a 256 -c -
    case $name in *.zip) unzip -oq "$tmp" ;; *) tar xzf "$tmp" ;; esac
fi
program=$(find_program)
program=${program%%$'\n'*}
mkdir -p models
# The first sentence downloads the model and the voice.
HF_HOME="$PWD/models" "$program" generate --quiet --voice "${VENUS_LOCAL_VOICE:-eve}" \
    --text "Hi, I'm Venus." --output-path hello.wav
echo "Ready. Play build/speech/hello.wav to hear it."
