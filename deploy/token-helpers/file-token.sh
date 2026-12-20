#!/bin/sh
# Prints the current origin token from token.jwt in the mirror's working
# directory. Another process (cron, your own fetcher) keeps token.jwt up to
# date; LiveMirror reads the JWT exp and asks again near expiry.
#
# See README.md for the helper contract.
set -eu
f="${LIVEMIRROR_STATE_DIR:-.}/token.jwt"
if [ ! -s "$f" ]; then
    echo "file-token: $f is missing or empty" >&2
    exit 1
fi
# Print the first non-empty line, trimmed.
awk 'NF {gsub(/^[ \t]+|[ \t]+$/,""); print; exit}' "$f"
