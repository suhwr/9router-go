#!/usr/bin/env bash
# Sign every file listed in a SHA256SUMS file. The gateway checks the result
# before it installs an update (internal/updater/signature.go).
#
#   RELEASE_SIGNING_KEY="$(cat release-key.pem)" scripts/sign-release.sh 1.9.22 SHA256SUMS.txt
#
# Create the key once, and keep it away from the machine that runs the gateway:
#
#   openssl genpkey -algorithm ed25519 -out release-key.pem
#   openssl pkey -in release-key.pem -pubout -outform DER | tail -c 32 | base64
#
# The first file is the repository secret RELEASE_SIGNING_KEY. The printed line
# is the repository variable RELEASE_PUBLIC_KEY.
set -euo pipefail

version="${1:?usage: sign-release.sh <version> <SHA256SUMS file>}"
sums="${2:?usage: sign-release.sh <version> <SHA256SUMS file>}"
: "${RELEASE_SIGNING_KEY:?RELEASE_SIGNING_KEY is not set}"

work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT
(umask 077 && printf '%s\n' "$RELEASE_SIGNING_KEY" > "$work/key.pem")

while read -r digest file; do
  file="${file#\*}"
  file="${file#./}"
  [ -n "$file" ] || continue
  printf '9router-go release\n%s\n%s\n%s\n' "${version#v}" "$(basename "$file")" "$digest" > "$work/message"
  openssl pkeyutl -sign -rawin -inkey "$work/key.pem" -in "$work/message" -out "$work/signature"
  base64 -w0 "$work/signature" > "$(dirname "$sums")/$(basename "$file").sig"
  echo "signed $file"
done < "$sums"
