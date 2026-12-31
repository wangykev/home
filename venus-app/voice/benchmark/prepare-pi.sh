#!/usr/bin/env bash
# Run only inside the isolated rehearsal directory. No system installation.
set -euo pipefail
for tool in curl sha256sum make c++ cc tar; do
    command -v "$tool" >/dev/null || { echo "Missing $tool on the Pi." >&2; exit 1; }
done
if ! command -v shasum >/dev/null; then
    # The model helper uses the macOS spelling.
    shasum() { shift 2; sha256sum "$@"; }
    export -f shasum
fi

bash voice/get-whisper.sh
if [[ ! -x build/bin/whisper-cli ]]; then
    echo "Building whisper.cpp 1.9.6 in the test directory. This may take several minutes."
    src=$(mktemp -d build/source.XXXXXXXX)
    curl -fsSL --proto '=https' --retry 2 -o "$src/release.tgz" \
        https://github.com/ggml-org/whisper.cpp/archive/refs/tags/v1.9.6.tar.gz
    echo "7ab15dc88022d2425ad94dcffd8abbf1b6d7018089b4e48d6b40780738e0b445  $src/release.tgz" | sha256sum -c -
    tar xzf "$src/release.tgz" --strip-components=1 -C "$src"
    cmake_cmd=(cmake)
    if ! command -v cmake >/dev/null; then
        command -v uv >/dev/null || { echo "Install cmake or uv on the Pi." >&2; exit 1; }
        cmake_cmd=(uv tool run --from cmake==3.31.6 cmake)
    fi
    "${cmake_cmd[@]}" -S "$src" -B build -DCMAKE_BUILD_TYPE=Release \
        -DBUILD_SHARED_LIBS=OFF -DWHISPER_BUILD_TESTS=OFF -DGGML_CCACHE=OFF \
        -DGGML_METAL=OFF -DGGML_BLAS=OFF > build/configure.log
    "${cmake_cmd[@]}" --build build --target whisper-cli -j 2
fi
build/bin/whisper-cli --version
