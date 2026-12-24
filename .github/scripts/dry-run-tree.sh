#!/usr/bin/env bash
# dry-run-tree.sh CATALOG KEYS makes addons/ of this checkout one that has published nothing and
# knows throwaway keys alone, which it puts into the directory KEYS as <name>.pem and <name>.pub.
# CATALOG is the program of addons/cmd/catalog. For the dry run of release.yml: with these keys
# nothing of the real catalog can be signed or read.
set -euo pipefail

catalog="$1" keys="$2"

mkdir -p "$keys"
for name in catalog publisher timestamp; do
  openssl genpkey -algorithm ed25519 -out "$keys/$name.pem"
  openssl pkey -in "$keys/$name.pem" -pubout | "$catalog" fingerprint | sed -n 1p > "$keys/$name.pub"
done

printf '{"timestamp_keys": ["%s"]}\n' "$(cat "$keys/timestamp.pub")" > addons/timestamp-keys.v3.json
printf '{"seq": 0, "sha256": ""}\n' > addons/root-floor.v3.json
printf '{"keys": [], "refs": [], "versions": [], "min_safe": {}}\n' > addons/revoked.v3.json
rm -f addons/mikan.publisher.rotate.json addons/mikan.publisher.rotate.json.sig
