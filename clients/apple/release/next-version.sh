#!/bin/bash
# Prints the tag of the next release of the apps, after the tags on stdin.
#   next-version.sh "pre-release"|"full release"
set -euo pipefail

kind=${1:-}
case "$kind" in
  "pre-release" | "full release") ;;
  *) echo "next-version.sh \"pre-release\"|\"full release\"" >&2; exit 2 ;;
esac

number='(0|[1-9][0-9]{0,5})'
pattern="^apple-v$number\.$number\.$number(-rc\.([1-9][0-9]{0,5}))?$"
# Versions as one number each, so that they can be compared.
million=1000000
released=0 tried=0 candidate=0
while IFS= read -r tag; do
  [[ "$tag" =~ $pattern ]] || continue
  version=$(((BASH_REMATCH[1] * million + BASH_REMATCH[2]) * million + BASH_REMATCH[3]))
  if [[ -z "${BASH_REMATCH[4]}" ]]; then
    if ((version > released)); then released=$version; fi
  elif ((version > tried)); then
    tried=$version candidate=${BASH_REMATCH[5]}
  elif ((version == tried && BASH_REMATCH[5] > candidate)); then
    candidate=${BASH_REMATCH[5]}
  fi
done

if ((tried > released)); then
  version=$tried
else
  # The first is 0.1.0.
  version=$((released > 0 ? released + 1 : million)) candidate=0
fi
tag="apple-v$((version / million / million)).$((version / million % million)).$((version % million))"
if [[ "$kind" == "pre-release" ]]; then tag="$tag-rc.$((candidate + 1))"; fi
echo "$tag"
