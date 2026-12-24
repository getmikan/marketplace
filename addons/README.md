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

## Tests of the payment adapters

`internal/provider/providertest` is the panel the adapters are tested against. It keeps to the
forms, limits and error codes of the contract in `spec/`, and fails a test whose adapter gets the
value of a secret. An adapter also plays the calls recorded from its v1, `payments/<id>/testdata/v1`.

`TestLive` of an adapter asks the provider itself: it checks the keys, opens an invoice nobody pays
and asks for its status. The settings and the keys are in a JSON file outside of the repository:

```json
{"settings": {"shop_id": "…"}, "secrets": {"secret_key": "…"}, "invoice": {}}
```

`invoice` may have fields of `payment.invoice` to send instead of the usual ones, such as `amount`
or `tg_id`. In PowerShell:

```powershell
$env:MIKAN_LIVE_FILE = 'C:\path\yookassa.json'; go test ./payments/yookassa -run TestLive -v
```

The test prints the host of the page of payment and neither keys nor addresses. For cryptobot and
rollypay the workflow `live` does the same with the test keys of the environment `payments-live`.

## Fakes of the payment providers

`cmd/fakeproviders` answers for all six providers on a stand: at the names of their APIs, by SNI,
with a certificate of the stand. Its control port pays, cancels and refunds invoices, sends the
notifications, true and forged, and takes a provider down; `go doc ./cmd/fakeproviders` lists the
calls. Its answers come from the goldens, not from the providers: a new method is right only after
`TestLive` says so. The image is for stands, nothing publishes it.
