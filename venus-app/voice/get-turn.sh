#!/usr/bin/env bash
# Set up Smart Turn, which hears whether a sentence is finished. Needs Python
# 3.11 or newer. It stays in build/turn, apart from the two small models.
set -euo pipefail
cd "$(dirname "$0")/.."
python=$(command -v python3 || command -v python)
"$python" -c 'pass' 2>/dev/null || python=python # Windows has a python3 that only opens its store.
mkdir -p build/turn
[[ -d build/turn/venv ]] || "$python" -m venv build/turn/venv
program=$(ls build/turn/venv/bin/python build/turn/venv/Scripts/python.exe 2>/dev/null | head -n 1)
"$program" -m pip install -q --disable-pip-version-check "numpy>=2.1,<3" "onnxruntime>=1.20,<2"
"$program" voice/turn/get_models.py
