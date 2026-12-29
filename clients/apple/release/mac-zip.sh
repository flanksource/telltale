#!/bin/bash
# Packs the app for a download, with its checksum beside it. With NOTARY_KEY_FILE,
# NOTARY_KEY_ID and NOTARY_ISSUER_ID, notarize.sh sends it to Apple first.
#   mac-zip.sh <app> <output.zip>
set -euo pipefail

app=$1 output=$2
if [[ -n "${NOTARY_KEY_FILE:-}" ]]; then
  ditto -c -k --keepParent "$app" "$output"
  "$(dirname "$0")/notarize.sh" "$output" "$app" execute
  rm "$output"
fi
ditto -c -k --keepParent "$app" "$output"
cd "$(dirname "$output")"
shasum -a 256 "$(basename "$output")" | tee "$(basename "$output").sha256"
