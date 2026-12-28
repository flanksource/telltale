#!/bin/bash
# Puts signing certificates into a keychain of their own, on a machine that is thrown
# away afterwards. CERTIFICATES is a .p12 in Base64, and CERTIFICATES_PASSWORD its
# password.
#   keychain.sh <folder>
set -euo pipefail
: "${CI:?It changes the list of keychains, so it only runs in CI}"

keychain="$1/signing.keychain-db" file="$1/certificates.p12"
password=$(uuidgen)
trap 'rm -f "$file"' EXIT
base64 -D <<< "${CERTIFICATES:?}" > "$file"
security create-keychain -p "$password" "$keychain"
security set-keychain-settings -lut 7200 "$keychain"
security unlock-keychain -p "$password" "$keychain"
security import "$file" -k "$keychain" -P "${CERTIFICATES_PASSWORD:?}" -T /usr/bin/codesign -T /usr/bin/pkgbuild
security set-key-partition-list -S apple-tool:,apple: -s -k "$password" "$keychain" > /dev/null
security list-keychains -d user -s "$keychain" login.keychain-db
security find-identity -v "$keychain"
