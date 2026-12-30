#!/bin/bash
# Fails if an app uses a function that Apple wants a reason for, and its PrivacyInfo.xcprivacy
# has none. App Store Connect refuses such an app. Needs Xcode.
#   privacy.sh <app>
set -euo pipefail
name=$(plutil -extract CFBundleExecutable raw "$1/Info.plist")
used=$(nm -u "$1/$name")
declared=$(plutil -extract NSPrivacyAccessedAPITypes json -o - "$1/PrivacyInfo.xcprivacy")
problems=0
# needs <category> <names of its functions and classes, as Apple lists them>
needs() {
  if [[ "$used"$'\n' =~ $'\n'(_|_OBJC_CLASS_\$_)($2)$'\n' && "$declared" != *"\"NSPrivacyAccessedAPICategory$1\""* ]]; then
    echo "::error::The app uses ${BASH_REMATCH[2]}, and clients/apple/iphone/PrivacyInfo.xcprivacy has no NSPrivacyAccessedAPICategory$1" >&2
    problems=1
  fi
}
needs FileTimestamp 'f?stat|fstatat|lstat|f?getattrlist|getattrlistat|getattrlistbulk|NSFileModificationDate|NSFileCreationDate|NSURLContentModificationDateKey|NSURLCreationDateKey'
needs SystemBootTime 'mach_absolute_time'
needs DiskSpace 'f?statfs|f?statvfs|NSFileSystemFreeSize|NSFileSystemSize|NSURLVolumeAvailableCapacity[A-Za-z]*Key|NSURLVolumeTotalCapacityKey'
needs UserDefaults 'NSUserDefaults'
exit "$problems"
