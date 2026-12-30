#!/bin/bash
# Lets a build in CI sign, on a Mac that is kept between jobs.
#   keychain.sh add <folder>      puts certificates into a keychain of their own, in front of
#                                 the others. CERTIFICATES is a .p12 in Base64, and
#                                 CERTIFICATES_PASSWORD its password
#   keychain.sh unlock            opens mac-builder's own keychain, and prints as settings for
#                                 mac-app.sh, mac-zip.sh and mac-tools.sh what to sign with:
#                                 Developer ID if it is there with a notary key, or else
#                                 the development certificate
#   keychain.sh remove <folder>   undoes both
set -euo pipefail
: "${CI:?It changes the keychains, so it only runs in CI}"

settings=${SETTINGS:-$HOME/.config/apple-signing}
own=${KEYCHAIN:-$HOME/Library/Keychains/ios-signing.keychain-db}
case "${1:-}" in
  add)
    keychain="$2/signing.keychain-db" file="$2/certificates.p12"
    password=$(uuidgen)
    trap 'rm -f "$file"' EXIT
    (umask 077 && base64 -D <<< "${CERTIFICATES:?}" > "$file")
    security create-keychain -p "$password" "$keychain"
    security set-keychain-settings -lut 7200 "$keychain"
    security unlock-keychain -p "$password" "$keychain"
    security import "$file" -k "$keychain" -P "${CERTIFICATES_PASSWORD:?}" -T /usr/bin/codesign -T /usr/bin/pkgbuild -T /usr/bin/productbuild
    security set-key-partition-list -S apple-tool:,apple: -s -k "$password" "$keychain" > /dev/null
    others=()
    while IFS= read -r other; do others+=("$other"); done < <(security list-keychains -d user | sed -E 's/^ *"(.*)"$/\1/')
    security list-keychains -d user -s "$keychain" "${others[@]}"
    security find-identity -v "$keychain"
    ;;
  unlock)
    security unlock-keychain -p "$(cat "$settings/keychain-password")" "$own"
    found=$(security find-identity -v "$own")
    echo "$found" >&2
    if [[ "$found" == *"Developer ID Application"* && "$found" == *"Developer ID Installer"* && -s "$settings/notary.p8" ]]; then
      if grep -q "Developer ID.*CSSMERR_" <<< "$found"; then
        echo "::error::This Mac doesn't trust its Developer ID certificates, so codesign would fail. If Apple's intermediate certificate is missing, run clients/apple/release/developer-id.sh chain on it" >&2
        exit 1
      fi
      work=$(mktemp -d)
      trap 'rm -rf "$work"' EXIT
      mkdir "$work/root"
      pkgbuild --quiet --root "$work/root" --identifier com.flanksource.telltale.try --version 1 "$work/try.pkg" >&2
      if ! productbuild --quiet --package "$work/try.pkg" --sign "Developer ID Installer" --timestamp=none "$work/signed.pkg" >&2; then
        echo "::error::productbuild can't sign with the Developer ID Installer certificate of this Mac, so there would be no telltale_macos.pkg. If its key doesn't allow that, run clients/apple/release/developer-id.sh install on it again" >&2
        exit 1
      fi
      id=$(cat "$settings/notary-key-id") issuer=$(cat "$settings/notary-issuer-id")
      echo "MACOS_APP_IDENTITY=Developer ID Application"
      echo "MACOS_INSTALLER_IDENTITY=Developer ID Installer"
      echo "NOTARY_KEY_FILE=$settings/notary.p8"
      echo "NOTARY_KEY_ID=$id"
      echo "NOTARY_ISSUER_ID=$issuer"
    else
      echo "::warning::There is no telltale_macos.pkg, and macOS blocks the app: this Mac needs both Developer ID certificates and a notary key" >&2
      echo "MACOS_APP_IDENTITY=Apple Development"
    fi
    ;;
  remove)
    if [[ -e "$2/signing.keychain-db" ]]; then security delete-keychain "$2/signing.keychain-db"; fi
    if [[ -e "$own" ]]; then security lock-keychain "$own"; fi
    rm -f "$2/notary.p8" "$2/vault.mobileprovision"
    ;;
  *)
    echo "keychain.sh add <folder>|unlock|remove <folder>" >&2
    exit 2
    ;;
esac
