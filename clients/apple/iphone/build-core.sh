#!/bin/bash
# Compiles cmd/telltale-vault-ios for the app. Needs Go and Xcode.
#   build-core.sh device|simulator
set -euo pipefail
cd "$(dirname "$0")"
case "$1" in
  device) sdk=iphoneos arch=arm64 minimum=-miphoneos-version-min=17.0 ;;
  simulator) sdk=iphonesimulator arch="$(uname -m)" minimum=-mios-simulator-version-min=17.0 ;;
  *) echo "build-core.sh device|simulator" >&2; exit 2 ;;
esac
flags="-arch $arch -isysroot $(xcrun --sdk "$sdk" --show-sdk-path) $minimum"
CC="$(xcrun --sdk "$sdk" --find clang)"
export CC CGO_CFLAGS="$flags" CGO_LDFLAGS="$flags" CGO_ENABLED=1 GOOS=ios GOARCH="${arch/x86_64/amd64}"
go build -trimpath -ldflags '-s -w' -buildmode=c-archive -o "Generated/$1/libtelltale.a" ../../../cmd/telltale-vault-ios
