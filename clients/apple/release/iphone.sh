#!/bin/bash
# Builds the app for an iPhone. Needs Go, Xcode and XcodeGen.
#   iphone.sh check <folder>        compiles it, unsigned, so no iPhone can run it
#   iphone.sh development <folder>  signs it for the iPhones that its profile lists, as
#                                   exported/TelltaleVault.ipa
#   iphone.sh testflight <folder>   signs it, checks the result and sends it to TestFlight
# The last two need VERSION, BUILD_NUMBER and IOS_PROFILE_FILE, and the profile's certificate
# in a keychain. testflight also needs NOTARY_KEY_FILE, NOTARY_KEY_ID and NOTARY_ISSUER_ID.
set -euo pipefail

mode=${1:-}
case "$mode" in check | development | testflight) ;; *) echo "iphone.sh check|development|testflight <folder>" >&2; exit 2 ;; esac
mkdir -p "$2"
folder=$(cd "$2" && pwd)
bundle=com.flanksource.telltale.vault

identity="Apple Development" attest=development
if [[ "$mode" == testflight ]]; then
  : "${NOTARY_KEY_ID:?}" "${NOTARY_ISSUER_ID:?}"
  key=$(cd "$(dirname "${NOTARY_KEY_FILE:?}")" && pwd)/$(basename "$NOTARY_KEY_FILE")
  identity="Apple Distribution" attest=production
fi
if [[ "$mode" != check ]]; then
  : "${VERSION:?}" "${BUILD_NUMBER:?}"
  profile="$folder/profile.plist"
  security cms -D -i "${IOS_PROFILE_FILE:?}" -o "$profile"
  team=$(plutil -extract TeamIdentifier.0 raw "$profile")
  name=$(plutil -extract Name raw "$profile")
  uuid=$(plutil -extract UUID raw "$profile")
  profiles="$HOME/Library/Developer/Xcode/UserData/Provisioning Profiles"
  mkdir -p "$profiles"
  cp "$IOS_PROFILE_FILE" "$profiles/$uuid.mobileprovision"
fi

cd "$(dirname "$0")/../iphone"
./build-core.sh device
xcodegen generate --quiet
xcode=(xcodebuild -quiet -project TelltaleVault.xcodeproj -scheme TelltaleVault
  -destination generic/platform=iOS -derivedDataPath "$folder/derived" -configuration Release)

if [[ "$mode" == check ]]; then
  "${xcode[@]}" build CODE_SIGNING_ALLOWED=NO
  exit
fi

"${xcode[@]}" archive -archivePath "$folder/vault.xcarchive" \
  MARKETING_VERSION="${VERSION%%-*}" CURRENT_PROJECT_VERSION="$BUILD_NUMBER" APP_ATTEST_ENVIRONMENT="$attest" \
  DEVELOPMENT_TEAM="$team" CODE_SIGN_STYLE=Manual CODE_SIGN_IDENTITY="$identity" VAULT_PROFILE="$name"

options="$folder/export.plist"
plutil -create xml1 "$options"
plutil -insert method -string app-store-connect "$options"
plutil -insert destination -string export "$options"
plutil -insert signingStyle -string manual "$options"
plutil -insert teamID -string "$team" "$options"
plutil -insert manageAppVersionAndBuildNumber -bool NO "$options"
plutil -insert provisioningProfiles -dictionary "$options"
plutil -insert "provisioningProfiles.${bundle//./\\.}" -string "$name" "$options"
export_archive() {
  xcodebuild -exportArchive -archivePath "$folder/vault.xcarchive" -exportPath "$folder/$1" -exportOptionsPlist "$options" "${@:2}"
}

if [[ "$mode" == development ]]; then
  # Xcode's export would have the app use Apple's production service for App Attest.
  mkdir -p "$folder/ipa/Payload" "$folder/exported"
  cp -R "$folder/vault.xcarchive/Products/Applications/TelltaleVault.app" "$folder/ipa/Payload/"
  ditto -c -k --keepParent "$folder/ipa/Payload" "$folder/exported/TelltaleVault.ipa"
else
  # What is sent cannot be taken back, so it is exported and checked first.
  export_archive exported
fi
unzip -q "$folder/exported/TelltaleVault.ipa" -d "$folder/unpacked"
app="$folder/unpacked/Payload/TelltaleVault.app"
codesign --verify --deep --strict "$app"
codesign -d --entitlements "$folder/entitlements.plist" --xml "$app"
expect() {
  local found
  found=$(plutil -extract "$2" raw "$1")
  if [[ "$found" != "$3" ]]; then echo "$2 is $found, not $3" >&2; exit 1; fi
}
expect "$folder/entitlements.plist" 'com\.apple\.developer\.devicecheck\.appattest-environment' "$attest"
expect "$app/Info.plist" TelltaleAppID "$team.$bundle"
expect "$app/Info.plist" CFBundleShortVersionString "${VERSION%%-*}"
expect "$app/Info.plist" CFBundleVersion "$BUILD_NUMBER"

if [[ "$mode" == development ]]; then exit; fi

plutil -replace destination -string upload "$options"
export_archive sent -authenticationKeyPath "$key" -authenticationKeyID "$NOTARY_KEY_ID" -authenticationKeyIssuerID "$NOTARY_ISSUER_ID"
