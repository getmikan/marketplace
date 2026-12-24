# Platega adapter

SBP, cards, Sberpay, international payments and crypto through
[Platega](https://docs.platega.com/), on protocol v3 ([how the adapters work](../README.md)).
Image: `ghcr.io/getmikan/adapter-platega`. Currency: RUB.

## Settings

| key | | where |
|---|---|---|
| `merchant_id` | | Platega dashboard → Settings (`X-MerchantId`) |
| `secret` | secret | the same place (`X-Secret`) |
| `method` | optional | 2 SBP QR, 3 ERIP, 11 cards, 12 international, 13 crypto, 14 Sberpay; empty: the payer picks on Platega's page |

Under Callback URLs in the dashboard, enter the notification URL the panel shows for this adapter.

## Behaviour

| | |
|---|---|
| check | `GET /transaction/<zero uuid>`: 404 means the credentials are accepted, 401 → `bad_credentials` at the key |
| invoice | `POST /v2/transaction/process` (or `/transaction/process` with `paymentMethod` when `method` is set); `orderId` and `payload` carry the idempotency key, `return` and `failedUrl` are `return_url`, without which there is no invoice. Platega has no idempotency keys or lookup by order, so a retried request may open a second link; only the stored one is checked and an unpaid one expires |
| status | `GET /transaction/<id>`: `CONFIRMED` → paid, `CANCELED` and `CHARGEBACKED` → canceled, else pending; amount and currency are Platega's: once the buyer picks a method the amount includes the fee Platega adds on top (5% for SBP). It comes with sixteen decimals, of which those past the kopecks are dropped |
| webhook | Platega sends `X-MerchantId` and `X-Secret` with every callback. The panel compares the key and hands on only its name, the adapter compares the merchant with the settings; if either differs, it is `bad_request`. `CONFIRMED` names the transaction, other statuses are ignored |
| refund | not supported (no `refund` capability) |

Errors: 401 and 403 → `bad_credentials`, 404 → `not_found`, 429, 5xx, a redirect and an answer
that is not JSON → `provider_unavailable`, other refusals → `platega_http_<status>`.

The panel takes payment pages on `pay.platega.io` alone. Platega's documentation says that the domain of
the page depends on the settings of the shop and may change: a shop with another one gets
`checkout_host_denied` and no invoice, and its host has to be added to `checkout_hosts`.

## What differs from the adapter of protocol v1

`testdata/v1` has the requests and the answers of that adapter, and the tests hold this one to them.

- The adapter never has the key, not even from a callback: see the webhook above.
- The check of the settings wants JSON. v1 took any 200, a page of a proxy too.
- v1 took no amount with a fraction of a kopeck, so a payment whose fee ends in one (5% on 169.15) was
  never seen paid.
