#!/bin/bash
# Works two sample networks in an iPhone simulator: it joins one and approves a request
# there, and it begins one and changes who administers it. It leaves a picture of each
# screen. Needs Xcode, XcodeGen, Go and jq.
#   test.sh <empty folder>
set -euo pipefail
mkdir -p "$1"
folder="$(cd "$1" && pwd)"
if [[ -n "$(ls -A "$folder")" ]]; then echo "$folder is not empty" >&2; exit 2; fi
cd "$(dirname "$0")"
app=com.flanksource.telltale.vault

./build-core.sh simulator
go build -o "$folder/serve" ../../../pkg/vault/vaulttest/sample/serve
go build -o "$folder/found" ../../../pkg/vault/vaulttest/sample/found
xcodegen generate --quiet

phone="$(xcrun simctl list devices available -j |
  jq -er '[.devices | to_entries[] | select(.key | contains("iOS")) | .value[] | select(.name | startswith("iPhone"))] | last | .udid')"
xcrun simctl boot "$phone"
trap 'kill $(jobs -p) 2>/dev/null; xcrun simctl shutdown "$phone"' EXIT
xcrun simctl bootstatus "$phone" -b >/dev/null
xcrun simctl spawn "$phone" notifyutil -s com.apple.BiometricKit.enrollmentChanged 1
xcrun simctl spawn "$phone" notifyutil -p com.apple.BiometricKit.enrollmentChanged
# Somebody whose face matches looks at the phone all the time.
while sleep 1; do xcrun simctl spawn "$phone" notifyutil -p com.apple.BiometricKit_Sim.pearl.match; done >/dev/null 2>&1 &

xcode=(xcodebuild -quiet -project TelltaleVault.xcodeproj -scheme TelltaleVault
  -destination "id=$phone" -derivedDataPath "$folder/derived" CODE_SIGN_IDENTITY=-)
"${xcode[@]}" build-for-testing

# work <test> <its folder> <faces that the phone should ask for>
work() {
  local status=0
  xcrun simctl uninstall "$phone" "$app"
  TEST_RUNNER_TELLTALE_TEST_FILES="$2" "${xcode[@]}" test-without-building "-only-testing:UITests/NetworkTests/$1" -resultBundlePath "$2/result.xcresult" || status=$?
  cat "$2/log.txt"
  if [[ $status != 0 ]]; then
    xcrun simctl io "$phone" screenshot "$2/at the end.png" >/dev/null 2>&1 || true
    # What was on the screen is in here. Xcode itself only names the test.
    xcrun xcresulttool get test-results summary --path "$2/result.xcresult" | jq -r '.testFailures[]? | .testName + ": " + .failureText' || true
    return "$status"
  fi
  diff <(printf '%s\n' "${@:3}") "$2/faces.txt" || { echo "the phone asked for other faces than it should" >&2; return 1; }
}

mkdir "$folder/join" "$folder/create"
"$folder/serve" ../../../examples/vault/partner-deploy.yaml "$folder/join" >"$folder/join/log.txt" 2>&1 &
# Once to read for an hour, also after the app started again, and once to approve.
work testJoinAndApprove "$folder/join" "Read your vault for an hour" "Approve github-token with github-app-key"
grep -q "^opened with the share of alice-iphone$" "$folder/join/log.txt" || { echo "no share of this phone opened the secret" >&2; exit 1; }

"$folder/found" "$folder/create" >"$folder/create/log.txt" 2>&1 &
for _ in {1..100}; do [[ -f "$folder/create/link.txt" ]] && break; sleep 0.2; done
# One face for the whole new vault. The phone then reads as a device.
work testCreateAndAdminister "$folder/create" "Create acme" "Read your vault for an hour" "Invite bob" "Change who administers acme" "Change who administers acme"
for _ in {1..50}; do grep -q "^removed$" "$folder/create/log.txt" && break; sleep 0.2; done
diff <(printf '%s\n' "the page shows $(cat "$folder/create/mark.txt")" "met as acme/bob" administers removed) "$folder/create/log.txt" || { echo "bob or the page saw something else than they should" >&2; exit 1; }
