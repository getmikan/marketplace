# Addons on protocol v3

A Go module of its own: the official payment adapters, the catalog and the registry for
addon protocol v3 of [mikan](https://github.com/Miroshka000/mikan). The packages in the root
of the repository serve protocol v2 and do not depend on it.

- The only dependency is mikan's Go SDK, `github.com/Miroshka000/mikan/sdk/addon-go`.
- Nothing here imports the root module, and images copy `addons/` alone.
- A change under `addons/` is no input of the v2 images and needs no new versions of them.

Nothing of protocol v3 is published yet.

`spec/` is the part of mikan's addon contract the catalog and the registry go by, as JSON. It
comes from the signed asset of a tag `addon-spec-<version>` of mikan, which `spec/SOURCE` names:
change a rule there, then take the new asset with `go run ./cmd/specasset -tag <tag>`. CI
compares the files with the asset. Until the first tag they come from a commit, and `SOURCE`
says what differs from it.

```sh
cd addons
go vet ./...
go test ./...
```
