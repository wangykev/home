#!/usr/bin/env bash
# From the isolated foreground directory on the Pi. Only Core receives the key.
set +x
set -euo pipefail
if [[ $# == 0 ]]; then
    echo 'Use --text for typing or --seconds 60 for the microphone.' >&2
    exit 2
fi
unset GEMINI_API_KEY GOOGLE_API_KEY
IFS= read -rs -p 'Gemini API key (hidden, this run only) › ' key
echo
# A one-use pipe keeps the key out of both argv and the process environment.
exec ./venus-core --gemini "$@" 3< <(printf '%s\n' "$key")
