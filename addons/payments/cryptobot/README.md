# CryptoBot adapter

Cryptocurrency through [@CryptoBot](https://t.me/CryptoBot)'s
[Crypto Pay API](https://help.crypt.bot/crypto-pay-api). Invoices are priced in fiat (RUB, USD or
EUR) and the payer picks the coin. Protocol: [payment adapters on protocol v3](../README.md).
Image: `ghcr.io/getmikan/adapter-cryptobot`.

## Settings

| Name | | Where |
|---|---|---|
| `token` | secret, required | @CryptoBot → Crypto Pay → My Apps → the app → API Token |
| `testnet` | boolean | on for an app made in [@CryptoTestnetBot](https://t.me/CryptoTestnetBot): calls go to `testnet-pay.crypt.bot` instead of `pay.crypt.bot` |

In the app's Webhooks, turn them on and enter the notification URL the panel shows for this method.

The panel puts the token into the header `Crypto-Pay-API-Token` and checks signatures by it. The
adapter never has it.

## Behaviour

| | |
|---|---|
| check | `getMe` on the network of the form, so a token of the other network is refused |
| invoice | Crypto Pay has no idempotency keys. The key goes into the `payload` of the invoice, and an active invoice with that payload, sum and currency among the 100 latest is returned instead of a second one. Otherwise `createInvoice` with `currency_type: fiat`, the amount as `"199.00"`, one hour to pay, the description cut to 1024 characters and a button back to `return_url` |
| status | `getInvoices` by the id: `paid` → paid, `expired` → canceled, anything else → pending. The amount and the fiat currency are CryptoBot's |
| webhook | `crypto-pay-api-signature` has to be the HMAC-SHA256 of the body keyed with the SHA-256 of the token. `invoice_paid` names the invoice, other updates are ignored |
| refund | none: Crypto Pay cannot refund an invoice |

The link of an invoice leads to the bot, on `t.me`. For an order from the website the adapter would
take `web_app_invoice_url`, but the manifest does not have the capability `browser_checkout`: the
host of that page is still to be seen in a live run. Add the host to `checkout_hosts` together with
the capability.

## Errors

| Code | When |
|---|---|
| `bad_credentials` | HTTP 401 or `UNAUTHORIZED` |
| `provider_unavailable` | HTTP 429 and 5xx, an answer that is not Crypto Pay's JSON, no answer |
| `not_found` | CryptoBot has no such invoice |
| `bad_request` | a forged or malformed notification, an id that is no invoice's |
| `cryptobot_<name>` | any other error of Crypto Pay, by its name in lowercase; `cryptobot_error` for one without a usable name |

## What differs from the adapter of protocol v1

`testdata/v1` has the requests and the answers of that adapter, and the tests hold this one to them.

- v1 returned an active invoice with the payload whatever its sum. A payload is `mikan-<payment id>`, and
  a panel installed anew on the same app counts from one again: its buyer would pay what the old one asked.
