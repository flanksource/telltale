#!/bin/bash
# Packs what a Mac needs besides the app, from an app that mac-app.sh built and signed:
#   telltale-enclave_darwin.tar.gz  the helper for keys in the Secure Enclave, which the
#                                   next releases of telltale bring along
#   telltale_macos.pkg              installs telltale and the helper in /usr/local/bin
#   mac-tools.sh <app> <folder with telltale_darwin_*.tar.gz> <version of those> <output folder>
# macOS blocks a .pkg that is not signed, so there is none without MACOS_INSTALLER_IDENTITY.
# UNSIGNED_PKG=1 makes one to look at. NOTARY_KEY_FILE, NOTARY_KEY_ID and NOTARY_ISSUER_ID
# are for Apple to notarize it.
set -euo pipefail

helper="$1/Contents/MacOS/telltale-enclave" archives=$2 version=$3
mkdir -p "$4"
output=$(cd "$4" && pwd)
work=$(mktemp -d "$output/pkg.XXXXXX")
trap 'rm -rf "$work"' EXIT

checksum() { (cd "$output" && shasum -a 256 "$1" | tee "$1.sha256"); }

codesign --verify --strict "$helper"
tar -czf "$output/telltale-enclave_darwin.tar.gz" -C "$(dirname "$helper")" telltale-enclave
checksum telltale-enclave_darwin.tar.gz

if [[ -z "${MACOS_INSTALLER_IDENTITY:-}" && -z "${UNSIGNED_PKG:-}" ]]; then
  echo "There is no telltale_macos.pkg: it needs a Developer ID Installer certificate" >&2
  exit
fi

root="$work/root/usr/local/bin"
mkdir -p "$root"
for arch in arm64 amd64; do
  mkdir "$work/$arch"
  tar -xzf "$archives/telltale_darwin_$arch.tar.gz" -C "$work/$arch" telltale
done
lipo -create "$work/arm64/telltale" "$work/amd64/telltale" -output "$root/telltale"
cp "$helper" "$root/"
sign=(codesign --force --options runtime --identifier com.flanksource.telltale --sign "${MACOS_APP_IDENTITY:--}")
if [[ -n "${MACOS_APP_IDENTITY:-}" ]]; then sign+=(--timestamp); fi
"${sign[@]}" "$root/telltale"
found=$("$root/telltale" --version)
if [[ "$found" != *"$version"* ]]; then echo "the archives have $found, not $version" >&2; exit 1; fi

package=(pkgbuild --root "$work/root" --identifier com.flanksource.telltale --version "${version#v}" --install-location /
  --min-os-version 13.0 --compression latest)
if [[ -n "${MACOS_INSTALLER_IDENTITY:-}" ]]; then package+=(--sign "$MACOS_INSTALLER_IDENTITY" --timestamp); fi
"${package[@]}" "$output/telltale_macos.pkg"
if [[ -n "${NOTARY_KEY_FILE:-}" ]]; then
  xcrun notarytool submit "$output/telltale_macos.pkg" --wait \
    --key "$NOTARY_KEY_FILE" --key-id "$NOTARY_KEY_ID" --issuer "$NOTARY_ISSUER_ID"
  xcrun stapler staple "$output/telltale_macos.pkg"
  spctl --assess --type install --verbose "$output/telltale_macos.pkg"
fi
checksum telltale_macos.pkg
