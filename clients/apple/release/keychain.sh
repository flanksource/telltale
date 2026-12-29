#!/bin/bash
# Lets a build in CI sign, on a Mac that is kept between jobs.
#   keychain.sh add <folder>      puts certificates into a keychain of their own, in front of
#                                 the others. CERTIFICATES is a .p12 in Base64, and
#                                 CERTIFICATES_PASSWORD its password
#   keychain.sh unlock            opens the keychain of mac-builder's development certificate
#   keychain.sh remove <folder>   undoes both
set -euo pipefail
: "${CI:?It changes the keychains, so it only runs in CI}"

development="$HOME/Library/Keychains/ios-signing.keychain-db"
case "${1:-}" in
  add)
    keychain="$2/signing.keychain-db" file="$2/certificates.p12"
    password=$(uuidgen)
    trap 'rm -f "$file"' EXIT
    (umask 077 && base64 -D <<< "${CERTIFICATES:?}" > "$file")
    security create-keychain -p "$password" "$keychain"
    security set-keychain-settings -lut 7200 "$keychain"
    security unlock-keychain -p "$password" "$keychain"
    security import "$file" -k "$keychain" -P "${CERTIFICATES_PASSWORD:?}" -T /usr/bin/codesign -T /usr/bin/pkgbuild
    security set-key-partition-list -S apple-tool:,apple: -s -k "$password" "$keychain" > /dev/null
    others=()
    while IFS= read -r other; do others+=("$other"); done < <(security list-keychains -d user | sed -E 's/^ *"(.*)"$/\1/')
    security list-keychains -d user -s "$keychain" "${others[@]}"
    security find-identity -v "$keychain"
    ;;
  unlock)
    security unlock-keychain -p "$(cat "$HOME/.config/apple-signing/keychain-password")" "$development"
    security find-identity -v -p codesigning "$development"
    ;;
  remove)
    if [[ -e "$2/signing.keychain-db" ]]; then security delete-keychain "$2/signing.keychain-db"; fi
    if [[ -e "$development" ]]; then security lock-keychain "$development"; fi
    rm -f "$2/notary.p8" "$2/vault.mobileprovision"
    ;;
  *)
    echo "keychain.sh add <folder>|unlock|remove <folder>" >&2
    exit 2
    ;;
esac
