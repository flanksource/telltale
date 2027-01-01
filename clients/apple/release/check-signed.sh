#!/bin/bash
# Checks that the Mac app of a release, and the one in its installer, are signed by us and
# accepted by macOS.
#   check-signed.sh <folder with the release> <empty folder>
# With NOTARY_OPTIONAL it only warns when Apple has not notarized them yet.
set -euo pipefail

release=$1 folder=$2
team=B62QT2N563
mkdir -p "$folder"
if [[ -n "$(ls -A "$folder")" ]]; then echo "$folder is not empty" >&2; exit 2; fi
installer="$release/telltale_macos.pkg"

signature=$(pkgutil --check-signature "$installer") || { echo "::error::$(basename "$installer") is missing or not signed" >&2; exit 1; }
echo "$signature"
if [[ "$signature" != *"Developer ID Installer: "*"($team)"* ]]; then
  echo "::error::$(basename "$installer") is not signed with our Developer ID" >&2
  exit 1
fi

# accepted <file> <app or installer> <execute|install>
accepted() {
  if spctl --assess --type "$3" --verbose "$1"; then return; fi
  if [[ -z "${NOTARY_OPTIONAL:-}" ]]; then
    echo "::error::macOS blocks the $2, because Apple has not notarized it" >&2
    exit 1
  fi
  echo "::warning::Apple has not notarized the $2 yet. Until then macOS blocks it"
}

ditto -x -k "$release/telltale-vault-macos.zip" "$folder/zip"
pkgutil --expand-full "$installer" "$folder/installer"
for app in "$folder/zip/Telltale vault.app" "$folder/installer/app.pkg/Payload/Applications/Telltale vault.app"; do
  codesign --verify --deep --strict \
    -R="anchor apple generic and certificate leaf[subject.OU] = \"$team\"" "$app"
  details=$(codesign -dv "$app" 2>&1)
  if [[ "$details" != *"(runtime)"* ]]; then echo "::error::$app has no hardened runtime" >&2; exit 1; fi
  accepted "$app" app execute
done
accepted "$installer" installer install
echo "The app and the installer are signed"
