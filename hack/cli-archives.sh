#!/usr/bin/env bash
# Builds the CLI for every platform a release offers, with the frontend and the
# Java agent that are already built, into .bin/cli.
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
for platform in ${PLATFORMS:-darwin/amd64 darwin/arm64 linux/amd64 linux/arm64 windows/amd64}; do
  os=${platform%/*}
  arch=${platform#*/}
  name=telltale_${os}_${arch}
  binary=telltale
  if [[ "$os" == windows ]]; then binary=telltale.exe; fi
  mkdir "$out/$name"
  CGO_ENABLED=0 GOOS=$os GOARCH=$arch go build -trimpath -ldflags "-s -w -X main.version=$version" -o "$out/$name/$binary" ./cmd/telltale
  if [[ "$os" == windows ]]; then
    (cd "$out/$name" && zip -q "../$name.zip" "$binary")
  else
    tar -czf "$out/$name.tar.gz" -C "$out/$name" "$binary"
  fi
  rm -rf "${out:?}/$name"
done
(cd "$out" && shasum -a 256 telltale_* | tee checksums.txt)
