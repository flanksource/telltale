#!/usr/bin/env bash
# Builds the CLI for every platform a release offers, with the frontend and the
# Java agent that are already built, into .bin/cli. PLATFORMS narrows it down.
# ENCLAVE is a telltale-enclave for the Mac archives, which this can't build.
set -euo pipefail
version=${VERSION:?VERSION is required}
for asset in webapp/dist/index.html pkg/agentinstall/java/assets/telltale-agent.jar; do
  if [[ ! -s "$asset" ]]; then
    echo "Missing $asset; run make build first" >&2
    exit 1
  fi
done

out=.bin/cli
rm -rf "$out"
mkdir -p "$out"
for platform in ${PLATFORMS:-darwin/amd64 darwin/arm64 linux/amd64 linux/arm64}; do
  os=${platform%/*}
  arch=${platform#*/}
  name=telltale_${os}_${arch}
  mkdir "$out/$name"
  CGO_ENABLED=0 GOOS=$os GOARCH=$arch go build -trimpath -ldflags "-s -w -X main.version=$version" -o "$out/$name/telltale" ./cmd/telltale
  files=(telltale)
  if [[ "$os" == darwin && -n "${ENCLAVE:-}" ]]; then
    install -m 755 "$ENCLAVE" "$out/$name/telltale-enclave"
    files+=(telltale-enclave)
  fi
  tar -czf "$out/$name.tar.gz" -C "$out/$name" "${files[@]}"
  rm -rf "${out:?}/$name"
done
(cd "$out" && shasum -a 256 telltale_* | tee checksums.txt)
