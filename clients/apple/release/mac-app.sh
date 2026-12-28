#!/bin/bash
# Builds "Telltale vault.app" with this checkout's telltale and telltale-enclave
# inside, and signs it: with MACOS_APP_IDENTITY, or else only for this Mac.
#   mac-app.sh <version> <build number> <folder>
# ARCHS is this Mac's by default. "arm64 x86_64" makes it run on every Mac.
set -euo pipefail

version=$1 build=$2
mkdir -p "$3"
folder=$(cd "$3" && pwd)
cd "$(dirname "$0")/../../.."
app="$folder/Telltale vault.app"
programs=(telltale telltale-enclave telltale-vault-app)
work=$(mktemp -d "$folder/build.XXXXXX")
trap 'rm -rf "$work"' EXIT

slices=()
for arch in ${ARCHS:-$(uname -m)}; do
  mkdir "$work/$arch"
  slices+=("$work/$arch")
  swift=(swift build --package-path clients/apple --scratch-path .tmp/swift -c release --arch "$arch")
  "${swift[@]}"
  products=$("${swift[@]}" --show-bin-path)
  cp "$products/telltale-enclave" "$products/telltale-vault-app" "$work/$arch/"
  CGO_ENABLED=0 GOOS=darwin GOARCH="${arch/x86_64/amd64}" go build -trimpath \
    -ldflags "-s -w -X main.version=$version" -o "$work/$arch/telltale" ./cmd/telltale
done

rm -rf "$app"
mkdir -p "$app/Contents/MacOS"
for program in "${programs[@]}"; do
  lipo -create "${slices[@]/%//$program}" -output "$app/Contents/MacOS/$program"
done
cp clients/apple/Sources/telltale-vault-app/Info.plist "$app/Contents/Info.plist"
# Apple allows only numbers here: 1.2.3-rc.1 is 1.2.3.
plutil -replace CFBundleShortVersionString -string "${version%%-*}" "$app/Contents/Info.plist"
plutil -replace CFBundleVersion -string "$build" "$app/Contents/Info.plist"

sign=(codesign --force --options runtime --sign "${MACOS_APP_IDENTITY:--}")
if [[ -n "${MACOS_APP_IDENTITY:-}" ]]; then sign+=(--timestamp); fi
# From the inside out: the app's signature covers the programs in it.
for program in telltale telltale-enclave; do
  "${sign[@]}" --identifier "com.flanksource.telltale.vault.$program" "$app/Contents/MacOS/$program"
done
"${sign[@]}" "$app"
codesign --verify --deep --strict "$app"
