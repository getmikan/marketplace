# Payment adapters on protocol v3

A payment adapter connects the [mikan](https://github.com/Miroshka000/mikan) panel to one
payment provider. This is the contract between the two. It is internal: only the official
adapters of this directory have it, the public SDK and its documentation do not, and it may
change together with them.

- **The panel** keeps the settings and the keys, creates and tracks payments and decides when
  one is paid. It trusts no notification by itself: it asks the adapter for the status of the
  invoice and compares the amount and the currency with its own.
- **The adapter** knows the provider's API and nothing about users or tariffs. It has no port,
  no network but the panel and no key of the provider in hand.

The machine-readable contract is mikan's `spec/addons`: `payment.provider` in `points.yaml` and
the `payment.*` kinds in `inbox.yaml`. Copies are in [`addons/spec`](../spec).

## How work comes

An adapter is a container with a manifest, `mikan.addon.json`. It polls the lane `payments` of
the panel's queue and answers the items in it; mikan's Go SDK does the polling. An item lives
for 40 seconds, or for as long as the buyer waits, if that is less. When he leaves early, the
adapter is not told: an invoice it makes after that is one the panel never asks about.

| Item | Body, besides `settings` and `secrets` | Result |
|---|---|---|
| `payment.check` | | `{"ok": true}` or `{"ok": false, "problems": [{"field", "code", "message"}]}` |
| `payment.invoice` | `payment_id`, `idempotency_key`, `amount`, `description`, `return_url`, `webhook_url`; with the capability: `receipt_email`, `browser_checkout`, `tg_id` | `{"external_id", "pay_url"}` |
| `payment.status` | `external_id` | `{"status", "amount"}`; the status is `pending`, `paid`, `canceled` or `refunded` |
| `payment.webhook` | `remote_ip`, `headers`, `secret_headers`, `body_base64` | `{"external_id"}`, or `{}` for a notification about no invoice |
| `payment.refund` | `external_id`, `amount`, `idempotency_key` | `{}` |

- `settings` are the fields of the form that are no secrets. `secrets` are only the names of
  those that have a value.
- `amount` is `{"minor": 19900, "currency": "RUB", "exp": 2}`: hundredths, whatever the currency.
- `external_id` is 1 to 256 visible ASCII characters.
- `pay_url` is `https` on a host of `checkout_hosts` in the manifest, without a user name and
  with no port but 443, up to 2048 characters. Anything else creates no invoice.
- `payment.check` comes when the admin saves the form, turns the method on or presses "Check".
  `settings` then has what the admin is about to save.
- The same `idempotency_key` is the same invoice. A refund of the same amount of the same
  invoice gives the money back once.
- `payment.webhook` proves nothing about a payment. After it the panel asks for the status.

### Errors

| Code | Retry | When |
|---|---|---|
| `bad_credentials` | no | The provider refused the keys. |
| `bad_request` | no | A malformed item or a forged notification. |
| `not_found` | no | The provider has no such invoice; a refund without the capability `refund`. |
| `<id>_<code>` | no | The provider's own refusal, such as `yookassa_refund_canceled`. |
| `adapter_misconfigured` | no | The adapter named a host or a secret its manifest does not have, or sent the panel a malformed request. |
| `provider_unavailable` | yes | The provider did not answer, answered nonsense or redirected; a secret has no value yet or has to be entered again; the traffic budget is spent. |
| `internal_error` | yes | The adapter panicked. |

The retry flag decides what happens next. Without it the payment keeps the code, and the
provider gets 403 for its notification. With it the panel leaves the method alone until its next
pass, and the provider gets 503 and sends the notification again. If the only word of a purchase
is a notification, as with Tribute, a wrong flag loses a paid purchase: refuse only what is
proven to be forged.

In `payment.check` a refusal is a problem of the form, at the field the adapter names. An error
with retry there means that the settings are not checked.

## Keys

The manifest says where each key goes, and the panel puts it there. The adapter names the
secret and never sees its value; the panel cuts it out of the answers too.

| Provider wants | In the manifest | In the adapter |
|---|---|---|
| a header | `"inject": {"header": "Authorization", "format": "Bearer {}"}` | `Secrets: []string{"api_token"}` in `Call.Fetch` |
| Basic with an id from the form | `"inject": {"basic": {"user": {"setting": "shop_id"}}}` | the same |
| an HMAC-SHA256 of the notification | `hosts` and `inject` only if the key also opens the API | `Call.Verify` with `HMACSHA256` |
| the same, keyed with the SHA-256 of the key | | `HMACSHA256KeySHA256` |
| the MD5 of `<data>:<key>` | | `MD5ColonSecret` |
| the key itself in a header of the notification | | `Notification.SecretHeader("X-Secret") == "secret"` |

- The panel compares every header of a notification with the keys. A header that has one is
  taken out of `headers`, and `secret_headers` has the name of the secret instead. Nothing the
  sender writes gets into `secret_headers`.
- While a key of the manifest has no value or has to be entered again, the panel hands over no
  notification: the provider gets 503 and sends it again.
- One notification has 8 checks of a signature.
- While `payment.check` is in hand, `Fetch` uses the keys the admin has just entered.
- `secrets.hosts` are a subset of `contributes.payment.api_hosts`. A new host in `api_hosts` or
  `checkout_hosts` waits for the admin's consent on every server, so it is not a small change.

## The library

[`internal/provider`](../internal/provider) is everything the adapters have in common: the
queue, the checks of the items and the results, requests, signatures, errors and the journal.

- `Call.Fetch` asks the panel to send a request. It waits for up to 15 seconds, and less when the
  item has less left. The panel makes 8 requests at a time for one adapter; the rest wait.
- `Fetch` never repeats a request the provider may have seen. Give the provider an idempotency
  key: the panel asks for the same invoice again.
- A redirect is an error: whoever is at its other end would get the key.
- An error that is no `*provider.Error` counts as `provider_unavailable`.
- The journal has a line for each item: the kind, the id of the invoice, the code and the time.
  Settings, descriptions, emails and Telegram ids never go there, nor into the text of an error.

[`internal/provider/providertest`](../internal/provider/providertest) is a panel for tests. It
plays the requests recorded from the adapters of protocol v1.

## Add an adapter

1. Create `addons/payments/<id>/` with `main.go`, `<id>.go`, `mikan.addon.json` and `README.md`.
   The directory, the end of `ref` (`getmikan/<id>`) and the image
   (`ghcr.io/getmikan/adapter-<id>`) have the same id.
2. In the manifest leave `runtime.digest`, `source.commit` and `publisher.key` as zeros, copied
   from another adapter: the catalog build fills them in. `runtime` asks for `"mem_mb": 64` and
   `"cpus": 0.25`.
3. Implement `provider.Provider`, and `provider.Refunder` with the capability `refund`. The whole
   `main`:

   ```go
   //go:embed mikan.addon.json
   var manifestJSON []byte

   func main() {
   	provider.Main(manifestJSON, func(provider.Deps) provider.Provider { return &yooKassa{} })
   }
   ```

4. Test it with `providertest`: every answer of the provider the adapter knows, a forged
   notification, a provider that is silent, redirects or answers with HTML.
5. Build the image from `addons/`; CI does it for amd64 and arm64:

   ```sh
   docker buildx build --platform linux/amd64,linux/arm64 --build-arg ADAPTER=<id> -f payments/Dockerfile .
   docker run --rm <image> --mikan-self-check
   ```

   `--mikan-self-check` prints the ref, the version and the range of the addon API and needs no
   network. The host asks for it before it puts an image to work.

Raise `version` with every change of the adapter, of `internal/provider`, of the Dockerfile or of
`go.mod`: they are inputs of the image, and the release plan refuses a changed image under an old
version.
