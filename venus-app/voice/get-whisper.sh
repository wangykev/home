#!/usr/bin/env bash
# Download only the English recognition model. No wake files or recordings.
set -euo pipefail
cd "$(dirname "$0")/.."
mkdir -p build/whisper
cd build/whisper
name=ggml-base.en.bin
sha=a03779c86df3323075f5e796cb2ce5029f00ec8869eee3fdfb897afe36c6d002
if [[ -e $name ]]; then
    printf '%s  %s\n' "$sha" "$name" | shasum -a 256 -c -
    exit
fi
tmp=$(mktemp "$name.XXXXXXXX")
trap 'rm -f "$tmp"' EXIT
curl --fail --location --proto '=https' --retry 2 --output "$tmp" \
    "https://huggingface.co/ggerganov/whisper.cpp/resolve/main/$name"
printf '%s  %s\n' "$sha" "$tmp" | shasum -a 256 -c -
mv -n "$tmp" "$name"
