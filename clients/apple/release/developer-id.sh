#!/bin/bash
# Gets mac-builder the two Developer ID certificates that software for everybody's Mac needs.
# The keys are made here, and Apple sees only the requests. Run it on mac-builder:
#   developer-id.sh request                              makes the keys, and what to give Apple
#   developer-id.sh install <application> <installer>    takes the two .cer files from Apple
#   developer-id.sh chain                                adds only Apple's intermediate certificate
# install and chain use sudo, for the system keychain.
# KEYCHAIN and SETTINGS are other places, to try it.
set -euo pipefail
umask 077

settings=${SETTINGS:-$HOME/.config/apple-signing}
keychain=${KEYCHAIN:-$HOME/Library/Keychains/ios-signing.keychain-db}
kinds=(application installer)
# What connects both certificates to Apple's root. It has to be in the system keychain: nobody is
# signed in where the runner works, so the system's own trust service checks the certificates, and
# that can't read a user's keychains. Over SSH they look trusted either way.
system=/Library/Keychains/System.keychain
intermediate=https://www.apple.com/certificateauthority/DeveloperIDG2CA.cer
intermediate_sha256=f16cd3c54c7f83cea4bf1a3e6a0819c8aaa8e4a1528fd144715f350643d2df3a

request() {
  local kind key
  for kind in "${kinds[@]}"; do
    key="$settings/developer-id-$kind.key"
    if [[ -e "$key" ]]; then echo "$key is there already" >&2; exit 1; fi
    openssl req -new -newkey rsa:2048 -nodes -sha256 -subj "/CN=Developer ID $kind of Flanksource" \
      -keyout "$key" -out "$settings/developer-id-$kind.certSigningRequest" 2> /dev/null
    openssl req -in "$settings/developer-id-$kind.certSigningRequest" -noout -verify 2>&1
  done
}

install_one() {
  local kind=$1 title=$2 file=$3 key="$settings/developer-id-$1.key" name
  openssl x509 -inform DER -in "$file" -out "$work/$kind.pem"
  name=$(openssl x509 -in "$work/$kind.pem" -noout -subject)
  if [[ "$name" != *"$title"* ]]; then echo "$file is not a $title certificate: $name" >&2; exit 1; fi
  if [[ "$(openssl x509 -in "$work/$kind.pem" -noout -pubkey)" != "$(openssl pkey -in "$key" -pubout)" ]]; then
    echo "$file was made from another request than $key" >&2
    exit 1
  fi
  openssl pkcs12 -export -inkey "$key" -in "$work/$kind.pem" -out "$work/$kind.p12" -passout "pass:$once"
}

chain() {
  curl -fsSL --max-time 60 -o "$work/intermediate.cer" "$intermediate"
  echo "$intermediate_sha256  $work/intermediate.cer" | shasum -a 256 -c - > /dev/null
  if [[ "$(security find-certificate -a -Z "$system" | tr '[:upper:]' '[:lower:]')" != *"$intermediate_sha256"* ]]; then
    sudo security add-certificates -k "$system" "$work/intermediate.cer"
  fi
}

install_both() {
  local kind password old
  # Both are checked before either goes in.
  install_one application "Developer ID Application" "$1"
  install_one installer "Developer ID Installer" "$2"
  password=$(cat "$settings/keychain-password")
  chain
  security unlock-keychain -p "$password" "$keychain"
  for kind in "${kinds[@]}"; do
    # A key that is there keeps the list of programs that may use it, so it has to go first.
    old=$(openssl x509 -in "$work/$kind.pem" -noout -fingerprint -sha1 | sed 's/.*=//; s/://g')
    if [[ "$(security find-identity "$keychain")" == *"$old"* ]]; then security delete-identity -Z "$old" "$keychain"; fi
    security import "$work/$kind.p12" -k "$keychain" -P "$once" -T /usr/bin/codesign -T /usr/bin/pkgbuild -T /usr/bin/productbuild
  done
  security set-key-partition-list -S apple-tool:,apple: -s -k "$password" "$keychain" > /dev/null
  security find-identity "$keychain" | grep "Developer ID" | sort -u
  security lock-keychain "$keychain"
}

work=$(mktemp -d) once=$(uuidgen)
trap 'rm -rf "$work"' EXIT
case "${1:-}:$#" in
  request:1) request ;;
  install:3) install_both "$2" "$3" ;;
  chain:1) chain ;;
  *) echo "developer-id.sh request | install <application.cer> <installer.cer> | chain" >&2; exit 2 ;;
esac
