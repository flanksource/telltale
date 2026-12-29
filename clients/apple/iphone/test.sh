#!/bin/bash
# Joins a sample network in an iPhone simulator, and approves a request there. It
# leaves a picture of each screen. Needs Xcode, XcodeGen, Go and jq.
#   test.sh <empty folder>
set -euo pipefail
mkdir -p "$1"
folder="$(cd "$1" && pwd)"
if [[ -n "$(ls -A "$folder")" ]]; then echo "$folder is not empty" >&2; exit 2; fi
cd "$(dirname "$0")"

./build-core.sh simulator
go build -o "$folder/serve" ../../../pkg/vault/vaulttest/sample/serve
xcodegen generate --quiet

phone="$(xcrun simctl list devices available -j |
  jq -er '[.devices | to_entries[] | select(.key | contains("iOS")) | .value[] | select(.name | startswith("iPhone"))] | last | .udid')"
xcrun simctl boot "$phone"
trap 'kill $(jobs -p) 2>/dev/null; xcrun simctl shutdown "$phone"' EXIT
xcrun simctl bootstatus "$phone" -b >/dev/null
xcrun simctl uninstall "$phone" com.flanksource.telltale.vault
xcrun simctl spawn "$phone" notifyutil -s com.apple.BiometricKit.enrollmentChanged 1
xcrun simctl spawn "$phone" notifyutil -p com.apple.BiometricKit.enrollmentChanged

"$folder/serve" ../../../examples/vault/partner-deploy.yaml "$folder" >"$folder/serve.log" 2>&1 &
# Somebody whose face matches looks at the phone all the time.
while sleep 1; do xcrun simctl spawn "$phone" notifyutil -p com.apple.BiometricKit_Sim.pearl.match; done >/dev/null 2>&1 &

status=0
TEST_RUNNER_TELLTALE_TEST_FILES="$folder" xcodebuild test -quiet -project TelltaleVault.xcodeproj -scheme TelltaleVault \
  -destination "id=$phone" -derivedDataPath "$folder/derived" CODE_SIGN_IDENTITY=- || status=$?
cat "$folder/serve.log"
# Once to read for an hour, also after the app started again, and once to approve.
diff <(printf '%s\n' "Read your vault for an hour" "Approve github-token with github-app-key") "$folder/faces.txt" || { echo "the phone asked for other faces than it should" >&2; exit 1; }
grep -q "^opened with the share of alice-iphone$" "$folder/serve.log" || { echo "no share of this phone opened the secret" >&2; exit 1; }
exit "$status"
