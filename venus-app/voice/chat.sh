#!/usr/bin/env bash
# From the isolated foreground directory on the Pi. Only Core receives the key.
set +x
set -euo pipefail
if [[ $# == 0 ]]; then
    echo 'Use --text for typing or --seconds 60 for the microphone.' >&2
    exit 2
fi
unset GEMINI_API_KEY GOOGLE_API_KEY
# Spoken replies need an ElevenLabs key file. Without one, replies stay as text.
speech_key=${VENUS_ELEVENLABS_KEY_FILE:-$HOME/.venus/elevenlabs.key}
if [[ -r $speech_key ]]; then
    export VENUS_ELEVENLABS_KEY_FILE=$speech_key
else
    unset VENUS_ELEVENLABS_KEY_FILE
    echo "No key at $speech_key. Replies will be text only."
fi
# An optional second key takes over when the first runs out of credits.
backup_key=${VENUS_ELEVENLABS_BACKUP_KEY_FILE:-$HOME/.venus/elevenlabs2.key}
if [[ -r $backup_key ]]; then
    export VENUS_ELEVENLABS_BACKUP_KEY_FILE=$backup_key
else
    unset VENUS_ELEVENLABS_BACKUP_KEY_FILE
fi
IFS= read -rs -p 'Gemini API key (hidden, this run only) › ' key
echo
# A one-use pipe keeps the key out of both argv and the process environment.
exec ./venus-core --gemini "$@" 3< <(printf '%s\n' "$key")
