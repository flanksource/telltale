#!/bin/bash
# Unpacks a download, and starts what is in it: the app with sample data, and the
# telltale that it brings.
#   try-mac.sh <zip> <version> <empty folder>
set -euo pipefail

zip=$1 version=$2 folder=$3
mkdir -p "$folder"
if [[ -n "$(ls -A "$folder")" ]]; then echo "$folder is not empty" >&2; exit 2; fi
ditto -x -k "$zip" "$folder"
app="$(cd "$folder" && pwd)/Telltale vault.app"
codesign --verify --deep --strict "$app"
"$app/Contents/MacOS/telltale" --version | tee "$folder/version.txt"
grep -qF "$version" "$folder/version.txt"
"$app/Contents/MacOS/telltale" vault --help >/dev/null

program="$app/Contents/MacOS/telltale-vault-app"
trap 'pkill -f "$program" || true' EXIT
# In the background, and hidden, for a Mac that somebody uses.
open -n -g -j "$app" --args --demo
sleep 5
pgrep -f "$program" >/dev/null || { echo "the app did not stay open" >&2; exit 1; }
echo "the app runs"
