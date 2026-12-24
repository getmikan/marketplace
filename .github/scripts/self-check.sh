#!/usr/bin/env bash
# self-check.sh ID DIR DOCKERFILE builds the image of an addon of addons/ for both architectures and
# asks each what it is, under the limits the host asks with: the answer has to be what the manifest
# says. DIR and DOCKERFILE are from the root of the repository. What is pushed after it comes from
# the layers the builder has made here.
set -euo pipefail

id="$1" dir="$2" dockerfile="$3"

want="$(jq -cS '{ref, version, addon_api: .engines["addon-api"]}' "$dir/mikan.addon.json")"
for arch in amd64 arm64; do
  docker buildx build --platform "linux/$arch" --build-arg "ADAPTER=$id" --file "$dockerfile" --provenance=false --load --tag "self-check:$arch" addons
  got="$(docker run --rm --pull never --network none --read-only --platform "linux/$arch" "self-check:$arch" --mikan-self-check | jq -cS .)"
  if [ "$got" != "$want" ]; then echo "::error::the image for $arch says it is $got, and the manifest $want"; exit 1; fi
done
