#!/usr/bin/env bash
# Inside a new tune.* directory. Link only the existing M6.1d static libraries.
set -euo pipefail
build="$(dirname "$PWD")/build"
src=$(sed -n 's/^CMAKE_HOME_DIRECTORY:INTERNAL=//p' "$build/CMakeCache.txt")
[[ $src == "$build"/source.* && -f $src/include/whisper.h ]] || {
    echo "Use the original speech-bench directory with the M6.1d source and build." >&2
    exit 1
}
printf '%s  %s\n' "$1" "$build/whisper/ggml-base.en.bin" | sha256sum -c -
lib="$build/ggml/src"
TMPDIR="$PWD" c++ -O3 -std=c++17 -I"$src/include" -I"$src/ggml/include" \
    voice/benchmark/warm.cpp "$build/src/libwhisper.a" "$lib/libggml.a" \
    "$lib/libggml-cpu.a" "$lib/libggml-base.a" -fopenmp -pthread -ldl -o warm
