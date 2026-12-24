# ЮKassa (YooKassa) adapter

Bank cards and SBP through [ЮKassa](https://yookassa.ru), API v3. Rubles only.
Contract: [payment adapters on protocol v3](../README.md). Image: `ghcr.io/getmikan/adapter-yookassa`.

## Settings

| Field | | Where |
|---|---|---|
| `shop_id` | digits | the YooKassa dashboard → Integration → API keys (shopId) |
| `secret_key` | secret | the same page; a `test_…` key of a test shop works the same way |
| `receipt_vat_code` | optional | [YooKassa VAT code](https://yookassa.ru/developers/payment-acceptance/receipts/54fz/yoomoney/parameters-values) from 1 to 12 for the subscription service |

The names are those of the adapter of protocol v1, so its settings move over as they are.

With a VAT code in the settings and an email from the buyer, the payment request has the data of a
receipt for one subscription service, and YooKassa emails the receipt. The panel asks for an email
only when the buyer pays on the website. If the shop requires receipts, payments from the bot and
the Mini App fail, as they come without an email: with such a shop, buy and renew on the website.

Test shops use the same API with their test keys, so there is no separate test switch.

In the dashboard → Integration → HTTP notifications, enter the notification URL the panel shows for
this adapter and turn on `payment.succeeded` and `payment.canceled`.

## Behaviour

Every request goes to `api.yookassa.ru` with Basic of the shop ID and the key. The panel puts both
there: the adapter reads neither.

| | |
|---|---|
| check | `GET /me`; 401 → `bad_credentials` at the field of the key |
| invoice | `POST /payments` with `Idempotence-Key: <idempotency_key>`, `capture: true`, a redirect to `return_url` (required), the description cut to 128 characters, metadata `mikan_payment_id` |
| status | `GET /payments/<id>`: `succeeded` → paid, `canceled` → canceled, anything else (`pending`, `waiting_for_capture`) → pending; the amount and the currency are YooKassa's |
| webhook | YooKassa does not sign notifications: the source address must be one of [YooKassa's](https://yookassa.ru/developers/using-api/webhooks#ip), else `bad_request`. `payment.*` events name the payment; others (`refund.*`) are about no invoice |
| refund | `GET /payments/<id>`, then `POST /refunds` with an `Idempotence-Key` made of the payment id and the amount; a `canceled` refund → `yookassa_refund_canceled` |

The keys of invoices and refunds are the same as in the adapter of protocol v1. A refund begun there
and repeated here gives the money back once.

Errors: 401 → `bad_credentials`, 404 → `not_found`, 429, 5xx, a redirect and an answer that is not
JSON → `provider_unavailable`, other refusals → `yookassa_<code>`. The journal has the field YooKassa
names, e.g. `yookassa_invalid_request` with `parameter receipt` when the shop requires receipts and
the payment has none.

## What differs from the adapter of protocol v1

`testdata/v1` has the requests and the answers of that adapter, and the tests hold this one to them.
Three answers it took for good are errors here:

- a refund in another currency than the payment's is `bad_request`: v1 gave back the same number in
  the currency of the payment;
- an answer to a refund that has no `status` is `provider_unavailable`, and the panel asks again with
  the same key;
- a new payment whose id could not be asked about later is `provider_unavailable`.
