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

## The catalog

An addon is `payments/<id>/` or `tools/<id>/` with a `mikan.addon.json`. The manifest there is a
template: `runtime.digest`, `source.commit` and `publisher.key` are zeros, which only the release
fills in.

```json
"commit": "0000000000000000000000000000000000000000"
"digest": "sha256:0000000000000000000000000000000000000000000000000000000000000000"
"key": "ed25519:MCowBQYDK2VwAyEAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="
```

An addon built from another repository has a `source.json` with its `repo`, `commit` and
`version` next to the manifest. Raise the version with every change of an image or a manifest:
one that is published never changes. The catalog keeps ten versions of an addon.

`cmd/catalog` plans, builds, signs and checks a release (`go doc ./cmd/catalog`). A release comes
out when an addon has a new version, when one of these files or the bot's ceiling in `spec/`
changes, and when the root has less than 60 days left:

- `revoked.v3.json` takes back a version, a whole addon (`refs`) or a key, and sets the oldest
  version that may run (`min_safe`). An addon that is published goes away only by a line in
  `refs`: servers stop what is gone from the root. A key that is revoked hands its place to no
  other: servers then wait for a mikan with the new key of getmikan in it, and stop what the old
  one signed. So its revocation comes with, or after, a version of every addon under the new key.

  ```json
  {
    "keys": [{"fp": "SHA256:…", "reason": "key leaked", "at": "2027-01-10T00:00:00Z"}],
    "refs": [{"ref": "getmikan/rollypay", "reason": "the provider closed", "at": "2027-02-01T00:00:00Z"}],
    "versions": [{"ref": "getmikan/telegram", "version": "3.0.0", "reason": "token in the log", "at": "2027-02-20T12:00:00Z"}],
    "min_safe": {"getmikan/telegram": "3.0.1"}
  }
  ```
- `timestamp-keys.v3.json` has the public keys of the catalog's freshness, one to four, as
  `openssl pkey -in key.pem -pubout | go run ./cmd/catalog fingerprint` prints them. To change
  the key, add the new one here, publish a root, change `MARKETPLACE_TIMESTAMP_KEY`, then drop
  the old one.
- `mikan.publisher.rotate.json` with its `.sig`, once there is one, changes the key of getmikan:
  `mikan-addon rotate` writes them, and `MARKETPLACE_PUBLISHER_KEY` becomes the new key.

`root-floor.v3.json` names the newest root the reviewer has approved. The freshness is signed for
no root below it, and the next release does not start from one: so a token that may write releases
cannot bring back an old catalog. `catalog build` prints the line for each root it signs: put it
here by a pull request once the release is out. Until that is done after the first release, no
other can be planned.

### What an official addon may be

`catalog check` holds every addon to mikan's contract before an image of it is built. CI runs it on
every push, and on a pull request into main it also prints, in the summary of the job `plan-v3`,
the permissions and hosts a version asks for that the last one did not.

- **A payment adapter** asks for nothing but `payment.provider`: a form, secrets it only names, and
  the hosts of its provider. Its manifest is the sample `internal/official/samples/<id>.json` in all
  but the version and the texts, so to add a host change the sample too, in the same pull request.
  The settings and secrets of its v1 (`samples/v1`) stay under their names, and a new required one
  needs a new major.
- **The bot** passes every check of the list `ci` in `spec/official/telegram.json`. It is built from
  a commit of mikan's dev or main whose check `telegrambot` is green; the check asks GitHub about
  that, except for a version that is published. A check added to the list fails the run until
  `internal/official` knows it.

```sh
go run ./cmd/catalog check -offline   # all but the questions to GitHub
```

## The registry of community addons

`cmd/registry` keeps the registry of protocol v3, `v3/` of
[getmikan/marketplace-community](https://github.com/getmikan/marketplace-community), and signs its
releases (`go doc ./cmd/registry`). It takes `mikan.addon.json` with its `.sig` from the latest
release of every repository with the topic `mikan-addon`. The rules are in `internal/registry`:

- The namespace of an addon is the owner of the repository in small letters. The first version pins
  it to the number of his account on GitHub and to his key. Whoever takes a freed name of GitHub
  gets neither.
- A new version that asks for nothing new goes to main by itself, and so does a new key with a
  rotation the old one signed (`mikan-addon rotate`).
- A pull request waits for a maintainer when the addon or its author is new, a scope is one the
  contract wants looked at or reaches further than the last time it was, a host is new in `egress`,
  in `bot.links` or among the values the author himself writes into the settings, the key changes
  without a rotation, or the repository is another one or has another name. Close it with the label
  `rejected` to turn the change down.
- Payment providers, the scopes a registry never takes, reserved namespaces, images outside of public
  registries, older versions and other bytes of a version that is out are refused. The summary of
  the run says why.
- A run reads forty repositories new to the registry, picked by chance when there are more: the topic
  is anybody's, and the token of the workflow has a thousand requests an hour. The addons the
  registry has are read every time.
- An addon never goes away by itself: servers stop what is gone from the root. A repository that is
  deleted, private or archived leaves the addon as it is. To take one back, add it to `refs` of
  `v3/revoked.json`, which has the form of `revoked.v3.json` above.

The registry keeps five versions of an addon. Its root lasts seven days, so the job signs it on
every run, news or not.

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
