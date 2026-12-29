#!/bin/bash
# Has Apple notarize a file with NOTARY_KEY_FILE, NOTARY_KEY_ID and NOTARY_ISSUER_ID, and
# attaches the answer, so that a Mac without a connection accepts it too.
# With NOTARY_LATER, it only sends the file: Apple can take days for a new Developer ID.
# Macs with a connection accept the same file once Apple is done.
#   notarize.sh <zip or pkg to send> <app or pkg to attach it to> execute|install
set -euo pipefail

key=(--key "$NOTARY_KEY_FILE" --key-id "$NOTARY_KEY_ID" --issuer "$NOTARY_ISSUER_ID")
if [[ -n "${NOTARY_LATER:-}" ]]; then
  xcrun notarytool submit "$1" "${key[@]}"
  exit
fi
xcrun notarytool submit "$1" --wait "${key[@]}"
# This fails if Apple refused it.
xcrun stapler staple "$2"
spctl --assess --type "$3" --verbose "$2"
