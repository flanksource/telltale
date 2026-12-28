#!/bin/bash
# Packs the app for a download, with its checksum beside it. With NOTARY_KEY_FILE,
# NOTARY_KEY_ID and NOTARY_ISSUER_ID, Apple notarizes it first.
#   mac-zip.sh <app> <output.zip>
set -euo pipefail

app=$1 output=$2
if [[ -n "${NOTARY_KEY_FILE:-}" ]]; then
  ditto -c -k --keepParent "$app" "$output"
  xcrun notarytool submit "$output" --wait \
    --key "$NOTARY_KEY_FILE" --key-id "$NOTARY_KEY_ID" --issuer "$NOTARY_ISSUER_ID"
  # So that a Mac without a connection accepts it too. This fails if Apple refused it.
  xcrun stapler staple "$app"
  spctl --assess --type execute --verbose "$app"
  rm "$output"
fi
ditto -c -k --keepParent "$app" "$output"
cd "$(dirname "$output")"
shasum -a 256 "$(basename "$output")" | tee "$(basename "$output").sha256"
