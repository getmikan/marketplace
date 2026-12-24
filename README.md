# mikan marketplace

Addons for the [mikan](https://github.com/Miroshka000/mikan) VPN panel, and the signed
catalog the panel installs them from. They come in packages:

- [`payments/`](payments): payment methods. Each is a small stateless HTTP service that
  connects the panel to one payment provider. The panel lists them under Payments →
  «Добавить способ оплаты»; the host pulls the adapter's image by digest and runs it next
  to the panel, on loopback. The contract between them is [PROTOCOL.md](PROTOCOL.md).
- [`tools/`](tools): everything else, such as the Telegram bot. They speak protocol 2,
  [PROTOCOL-v2.md](PROTOCOL-v2.md): they call the panel's API for addons with the
  permissions the admin approved, and a bot works through the panel's Bot API proxy.

A panel reads this catalog from 0.5.2.0 on (0.5.1.1-rc.12 among the betas): that is the
oldest panel any addon here installs on, whatever older one is named below (see
[Releases and signing](#releases-and-signing)).

## Tools

| id | | Kind |
|---|---|---|
| [`telegram`](tools/telegram) | the official mikan bot: subscription menu, purchases, devices, notices. Built from mikan's source at the release its version names | `bot`, mode `client` |

Each needs panel 0.5.1.0 or later (the bot: the release it is built from).

## Payment methods

| id | Provider | Currencies | Capabilities |
|---|---|---|---|
| [`yookassa`](payments/yookassa) | ЮKassa: bank cards and SBP | RUB | webhook, refund |
| [`cardlink`](payments/cardlink) | Cardlink: bank cards and SBP | RUB, USD, EUR | webhook |
| [`cryptobot`](payments/cryptobot) | @CryptoBot (Crypto Pay): cryptocurrency, priced in fiat | RUB, USD, EUR | webhook |
| [`platega`](payments/platega) | Platega: SBP, cards, Sberpay, crypto | RUB | webhook |
| [`rollypay`](payments/rollypay) | RollyPay: SBP, cards, crypto | RUB | webhook |
| [`tribute`](payments/tribute) | Tribute: cards, SBP, Wallet and Stars, in Telegram only | RUB, USD, EUR | webhook, telegram_buyer |

Each needs panel 0.4.3 or later; `tribute` needs 0.5.4.0, the first panel that tells an
adapter who pays.

## Layout

```
addons/              the addons of protocol v3 and their catalog, a Go module of its own (addons/README.md)
payments/<id>/       one payment adapter: main.go, the provider client, tests, adapter.json, Dockerfile
tools/<id>/          one tool (protocol 2): adapter.json, Dockerfile, its code when it lives here
internal/adapter/    the shared server of protocol 1: env, loopback check, Bearer auth, limits, errors, settings validation
internal/catalog/    adapter.json and index.json: types, checks, signing
cmd/index/           builds and signs dist/index.json; verifies it
internal/community/  the registry of community addons: snapshots, checks, the sync plan, the GitHub API
cmd/community/       the indexer of getmikan/marketplace-community: sync, build, verify
PROTOCOL.md          protocol 1, for payment adapter authors
PROTOCOL-v2.md       protocol 2, for the authors of every other addon
```

Go 1.27, standard library only.

```sh
gofmt -l . && go vet ./... && go test ./...
docker buildx build --platform linux/amd64 -f payments/yookassa/Dockerfile -t adapter-yookassa:dev --load .
docker run --rm --network host -e MIKAN_ADAPTER_LISTEN=127.0.0.1:41873 -e MIKAN_ADAPTER_TOKEN=test adapter-yookassa:dev
curl -H 'Authorization: Bearer test' http://127.0.0.1:41873/v1/info
```

## Writing a payment adapter

1. Read [PROTOCOL.md](PROTOCOL.md), especially the security section.
2. Create `payments/<id>/` (lowercase letters, digits, dashes; an id is unique across the
   packages):
   - `adapter.json`, the catalog entry without the digest:
     ```json
     {
       "id": "examplepay",
       "category": "payments",
       "name": {"ru": "Example Pay", "en": "Example Pay"},
       "description": {"ru": "Карты", "en": "Cards"},
       "version": "1.0.0",
       "protocol": 1,
       "image": "ghcr.io/getmikan/adapter-examplepay",
       "min_panel": "0.4.3",
       "homepage": "https://github.com/getmikan/marketplace/tree/main/payments/examplepay"
     }
     ```
     `category` is the package, the directory it is in. `version` belongs to this
     adapter. Increase it when its code, Dockerfile, embedded manifest, or shared server
     code changes.
   - `main.go` embeds `adapter.json` and calls `adapter.Run` with your provider, which
     implements `adapter.Provider` (and `adapter.Refunder` with the `refund` capability).
     The server validates the settings against your `Info().Settings`, checks invoice
     requests, maps errors and logs requests; your code only talks to the provider. Return
     `*adapter.Error` (`adapter.BadCredentials`, `adapter.NotFound`, `adapter.Refused`, …)
     for answers the admin should see; any other error becomes `provider_unavailable`
     without its text. Use `adapter.HTTPClient()` (15 s timeout) for provider calls.
   - Tests with an `httptest` fake of the provider, through `adapter.NewHandler`: info,
     check with good and bad credentials, the idempotency key and the amount of a new
     invoice, the status mapping with amount and currency, a valid, a forged and an
     ignored webhook, and that the secrets never reach the log. The adapters here show how.
   - `Dockerfile`: copy one of the existing ones and change the id.
   - `README.md`: the settings, where to find them, the webhook setup.
3. Open a pull request. CI runs gofmt, vet, the tests and builds the image for amd64 and
   arm64; `go run ./cmd/index list` checks every `adapter.json`, and the release plan from
   the last catalog (`plan`) that a changed adapter has a new version.

## Releases and signing

Each adapter has its own version. To release a changed adapter, increase only its
`adapter.json` version and merge the change to `main`. [release.yml](.github/workflows/release.yml)
then:

1. Runs tests and verifies the previous release's `index.json.sig2` with the catalog's
   public key. It compares the previous release tag with the new commit.
2. Requires a newer adapter version for changes to its image inputs, a new base image in
   its Dockerfile included (dependabot proposes those weekly). Documentation and
   tests alone need no bump. A change to shared server code or Go dependencies requires
   a version increase for every adapter whose Dockerfile copies them (not the telegram
   tool, which builds mikan's source). Versions are `x.y.z`, optionally with a fourth
   number and a prerelease, as mikan's (`0.5.1.0-rc.6`).
3. Builds and pushes only changed images for amd64 and arm64, each tagged with its own
   adapter version (also passed to the build as `VERSION`). Unchanged image digests come
   from the verified previous catalog.
4. Waits for the maintainer's approval in the `catalog` environment, within 30 days (GitHub
   fails the job after that), then signs a new complete catalog and publishes it under an
   automatic `catalog-<run>-<attempt>` tag. The panel reads
   `releases/latest/download/index.json`.

Unrelated documentation and workflow changes do not publish a new catalog. An unavailable
previous release, invalid signature, unknown image input, or missing digest fails the
release. Adapter removal needs a separate explicit process.

`index.json.sig2` is `base64(ed25519.Sign(key, "mikan catalog v1\n" + <exact bytes of index.json>))`:
the catalog's own key, in a context of its own, so a signature made for another kind of
document never passes for the catalog. The panel and the host check it with the public key
built into them, `Z4QfL07dI/IRReSe6Gr76UcxxPoy4i2GiClBv8RcNuo=` (mikan's
`internal/release.CatalogKey`). Panels before 0.5.2.0 (before 0.5.1.1-rc.12 among the betas)
read only `index.json.sig`, signed by mikan's first release key, which is no longer published:
they cannot read the catalog at all, so installing or updating an addon fails (installed ones
keep running) until the panel is updated.

### The catalog of protocol v3

The addons of protocol v3 are in [`addons/`](addons), a Go module of its own, and
[its README](addons/README.md#the-catalog) says what makes a release of them due. Their catalog is
a second set of files in the same releases: `index.v3.json`, the root, with a `.sig`; the documents
and signed manifests it leads to; and `timestamp.v3.json` with a `.sig`, the freshness of the root.
A release carries both catalogs, and the one that has not changed goes on byte for byte.

Nothing of v3 is published until `release.yml` is run by hand on `main` with **`first_v3`**. Before
that, merges release `index.json` alone, as described above, and need none of the keys below. After
that:

1. `plan-v3` compares `addons/` with the last release. If it fails, the run is red, and a changed
   `index.json` still comes out with v3 as it was.
2. `image-v3` builds each new version for amd64 and arm64, asks the image what it is and pushes it.
   A version that has been pushed is never pushed again, so if the run fails later, run its failed
   jobs again: in a new run the version has to be raised. A failed image holds both catalogs back.
3. `publish` waits for the maintainer's approval, signs, and leaves the release as a draft.
4. `timestamp` signs the freshness of that very root and publishes the draft. If it fails, the
   previous release stays the latest: run the job again. A draft that is not wanted is deleted by
   hand.
5. The summary of the run has a line for `addons/root-floor.v3.json`: merge it by a pull request
   soon. The freshness is signed for no root below it, and until the first of these lines is in
   `main`, v3 has no further release and the daily run fails.

The freshness holds for seven days, and [timestamp.yml](.github/workflows/timestamp.yml) renews it
every day, without an approval. A server that sees no freshness in force installs and updates
nothing, so a red run of it needs a look within the week. It is red as well when the root itself has
less than 30 days left: the root holds for 180, and any run of `release.yml` on `main` signs a new
one in its last 60.

Run `release.yml` with **`dry_run`** on any branch to see both catalogs built: the images are not
pushed, the keys are thrown away, and there is no release.

### Keys and environments

The repository needs:

- the secret **`MARKETPLACE_CATALOG_KEY`** of the environment `catalog`, which deploys from
  `main` only and has the maintainer as a required reviewer: the PEM (PKCS#8) Ed25519
  private key of the public key above. The workflow refuses to publish a catalog that this
  public key does not verify;
- for protocol v3, from the first publication on: the secret **`MARKETPLACE_PUBLISHER_KEY`** of the
  same environment, which signs the manifests, and the secret **`MARKETPLACE_TIMESTAMP_KEY`** of an
  environment `catalog-timestamp`, which deploys from `main` only and has no reviewer. Both are
  keys of the same kind, three different ones in all. The public half of the last goes into
  `addons/timestamp-keys.v3.json`. Make the environment by hand before the first publication: a job
  that names a missing one makes it, open to every branch;
- immutable releases stay off in the settings of the repository: the freshness of v3 is replaced
  every day in a release that is out;
- after the first push of each image, make the package `adapter-<id>` (`tool-<id>` for a
  tool) **public** in the
  organization's packages settings (GitHub creates new packages private, and the host pulls
  without credentials), and check that it is linked to this repository.

Check a published catalog by hand:

```sh
curl -fsSLO https://github.com/getmikan/marketplace/releases/latest/download/index.json
curl -fsSLO https://github.com/getmikan/marketplace/releases/latest/download/index.json.sig2
go run ./cmd/index verify index.json
```

The catalog of protocol v3, all of its files:

```sh
mkdir v3 && gh release download --repo getmikan/marketplace --dir v3 --pattern '*'
cd addons && go run ./cmd/catalog verify ../v3
```

## ⛔ Forks and third-party addons

> [!CAUTION]
> Official addons are only the ones in this repository's signed catalog, with images under `ghcr.io/getmikan/`. **The mikan project considers every fork of an addon, every third-party catalog and every "unofficial" addon potentially unsafe.** They are not ours: we do not review or support them and are not responsible for how they work. The panel marks them as not verified by mikan.

Third-party addons are listed in [getmikan/marketplace-community](https://github.com/getmikan/marketplace-community):
snapshots of the authors' releases, synced every hour by `cmd/community` (its README says
how an addon gets there and how it is revoked). Being listed there is not a review either.

## License

[GPL-3.0-only](LICENSE), as the panel.
