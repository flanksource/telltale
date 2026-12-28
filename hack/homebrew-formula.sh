#!/usr/bin/env bash
# Prints the Homebrew formula of a release, for flanksource/homebrew-tap.
#   homebrew-formula.sh <version> <checksums.txt>
# URL is where the archives are, instead of the release.
set -euo pipefail
version=${1:?a version such as v1.2.3 is required} checksums=${2:?checksums.txt is required}
url=${URL:-https://github.com/flanksource/telltale/releases/download/$version}
if [[ ! "$version" =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]]; then
  echo "$version is not the version of a release" >&2
  exit 2
fi

sum() {
  local found
  found=$(awk -v file="telltale_$1.tar.gz" '$2 == file || $2 == "*" file { print $1 }' "$checksums")
  if [[ ! "$found" =~ ^[0-9a-f]{64}$ ]]; then
    echo "$checksums has no single checksum of telltale_$1.tar.gz" >&2
    exit 1
  fi
  echo "$found"
}
darwin_arm64=$(sum darwin_arm64)
darwin_amd64=$(sum darwin_amd64)
linux_arm64=$(sum linux_arm64)
linux_amd64=$(sum linux_amd64)

cat <<EOF
# Written by the release of flanksource/telltale. A change here is lost with the next one.
class Telltale < Formula
  desc "Trace JVMs, databases and HTTP, and keep secrets that nobody has alone"
  homepage "https://github.com/flanksource/telltale"
  version "${version#v}"
  license "BUSL-1.1"

  on_macos do
    on_arm do
      url "$url/telltale_darwin_arm64.tar.gz"
      sha256 "$darwin_arm64"
    end
    on_intel do
      url "$url/telltale_darwin_amd64.tar.gz"
      sha256 "$darwin_amd64"
    end
  end

  on_linux do
    on_arm do
      url "$url/telltale_linux_arm64.tar.gz"
      sha256 "$linux_arm64"
    end
    on_intel do
      url "$url/telltale_linux_amd64.tar.gz"
      sha256 "$linux_amd64"
    end
  end

  def install
    bin.install "telltale"
    # Keys in a Mac's Secure Enclave need it.
    bin.install "telltale-enclave" if File.exist?("telltale-enclave")
    generate_completions_from_executable(bin/"telltale", "completion")
  end

  test do
    assert_match version.to_s, shell_output("#{bin}/telltale --version")
  end
end
EOF
