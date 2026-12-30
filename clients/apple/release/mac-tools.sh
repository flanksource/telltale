#!/bin/bash
# Packs an app that mac-app.sh built and signed:
#   telltale-enclave_darwin.tar.gz  the helper for keys in the Secure Enclave, which the
#                                   next releases of telltale bring along
#   telltale_macos.pkg              installs the app, links its commands into /usr/local/bin,
#                                   and asks whether to open it at login
#   mac-tools.sh <app> <version> <output folder>
# macOS blocks a .pkg that is not signed, so there is none without MACOS_INSTALLER_IDENTITY.
# UNSIGNED_PKG=1 makes one to look at. NOTARY_KEY_FILE, NOTARY_KEY_ID and NOTARY_ISSUER_ID
# are for notarize.sh.
set -euo pipefail

app=$1 version=$2
here=$(cd "$(dirname "$0")" && pwd)
mkdir -p "$3"
output=$(cd "$3" && pwd)
work=$(mktemp -d "$output/pkg.XXXXXX")
trap 'rm -rf "$work"' EXIT

checksum() { (cd "$output" && shasum -a 256 "$1" | tee "$1.sha256"); }

codesign --verify --deep --strict "$app"
tar -czf "$output/telltale-enclave_darwin.tar.gz" -C "$app/Contents/MacOS" telltale-enclave
checksum telltale-enclave_darwin.tar.gz

if [[ -z "${MACOS_INSTALLER_IDENTITY:-}" && -z "${UNSIGNED_PKG:-}" ]]; then
  echo "There is no telltale_macos.pkg: it needs a Developer ID Installer certificate" >&2
  exit
fi

mkdir -p "$work/root/Applications" "$work/packages"
ditto "$app" "$work/root/Applications/Telltale vault.app"
# Otherwise macOS would update a copy that it finds elsewhere, such as in Downloads, and
# would leave the app as it is if the one there has a higher build number.
pkgbuild --analyze --root "$work/root" "$work/components.plist"
plutil -replace 0.BundleIsRelocatable -bool false "$work/components.plist"
plutil -replace 0.BundleIsVersionChecked -bool false "$work/components.plist"
pkgbuild --root "$work/root" --component-plist "$work/components.plist" --scripts "$here/pkg/app" --install-location / \
  --identifier com.flanksource.telltale.vault.app --version "$version" --min-os-version 13.0 --compression latest "$work/packages/app.pkg"
pkgbuild --nopayload --scripts "$here/pkg/login" --identifier com.flanksource.telltale.vault.login --version "$version" "$work/packages/login.pkg"

sed "s/@VERSION@/$version/" "$here/pkg/distribution.xml" > "$work/distribution.xml"
package=(productbuild --distribution "$work/distribution.xml" --package-path "$work/packages" --resources "$here/pkg/pages")
if [[ -n "${MACOS_INSTALLER_IDENTITY:-}" ]]; then package+=(--sign "$MACOS_INSTALLER_IDENTITY" --timestamp); fi
"${package[@]}" "$output/telltale_macos.pkg"

# What is in the package has to be the app as it was signed.
pkgutil --expand-full "$output/telltale_macos.pkg" "$work/expanded"
codesign --verify --deep --strict "$work/expanded/app.pkg/Payload/Applications/Telltale vault.app"
if [[ -n "${NOTARY_KEY_FILE:-}" ]]; then
  "$here/notarize.sh" "$output/telltale_macos.pkg" "$output/telltale_macos.pkg" install
fi
checksum telltale_macos.pkg
