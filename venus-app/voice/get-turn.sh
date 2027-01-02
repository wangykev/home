#!/usr/bin/env bash
# Set up Smart Turn, which hears whether a sentence is finished. Needs Python
# 3.11 or newer. It stays in build/turn, apart from the two small models.
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd -P)
cd "$here/.."
build=build models=voice/turn/get_models.py
if [[ ! -f $models ]]; then # A release shares these between versions.
    build=../build models=voice/get_models.py
fi
python=$(command -v python3 || command -v python)
"$python" -c 'pass' 2>/dev/null || python=python # Windows has a python3 that only opens its store.
mkdir -p "$build/turn"
packages=("numpy>=2.1,<3" "onnxruntime>=1.20,<2")
if "$python" -c 'import ensurepip' 2>/dev/null; then
    [[ -d $build/turn/venv ]] || "$python" -m venv "$build/turn/venv"
    program=$(ls "$build"/turn/venv/bin/python "$build"/turn/venv/Scripts/python.exe 2>/dev/null | head -n 1)
    "$program" -m pip install -q --disable-pip-version-check "${packages[@]}"
else # Debian leaves pip out. uv is on the Pi already.
    export PATH="$HOME/.local/bin:/usr/local/lib/venus:$PATH"
    [[ -d $build/turn/venv ]] || uv venv -q --python "$python" "$build/turn/venv"
    program=$build/turn/venv/bin/python
    uv pip install -q --python "$program" "${packages[@]}"
fi
"$program" "$models"
