# Addons on protocol v3

A Go module of its own: the official payment adapters, the catalog and the registry for
addon protocol v3 of [mikan](https://github.com/Miroshka000/mikan). The packages in the root
of the repository serve protocol v2 and do not depend on it.

- The only dependency is mikan's Go SDK, `github.com/Miroshka000/mikan/sdk/addon-go`.
- Nothing here imports the root module, and images copy `addons/` alone.
- A change under `addons/` is no input of the v2 images and needs no new versions of them.

Nothing of protocol v3 is published yet.

```sh
cd addons
go vet ./...
go test ./...
```
