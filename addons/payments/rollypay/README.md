# RollyPay adapter

SBP, cards and crypto through [RollyPay](https://docs.rollypay.io/), in RUB. Protocol:
[payment adapters on protocol v3](../README.md). Image: `ghcr.io/getmikan/adapter-rollypay`. API:
`https://rollypay.io/api/v1`.

## Settings

| Name | | Where |
|---|---|---|
| `api_key` | secret, required | RollyPay dashboard → terminal settings; one key, one terminal |
| `signing_secret` | secret, required | the same place; it signs notifications and opens nothing |
| `method` | `sbp`, `card`, `intl_card` or `crypto` | without it the payer picks on RollyPay's page |
| `test` | boolean | sandbox payments, no real money |

Set the notification URL the panel shows for this method as the terminal's `callback_url`.

The panel puts the API key into the header `X-API-Key` and checks signatures by the signing secret.
The adapter has neither.

## Behaviour

| | |
|---|---|
| check | `GET /terminals` has to give a terminal. The balance would need `terminal_id`, though the documentation says the key is enough. The signing secret cannot be checked before the first notification |
| invoice | `POST /payments` with the idempotency key as `order_id`: RollyPay has one payment for an order. On 409 the live payment of the order (`created`, `processing` or `paid`) is read from `GET /payments?order_id=` and returned; without one the answer is `rollypay_order_exists` |
| status | `GET /payments/<id>`: `paid` → paid; `expired`, `canceled`, `chargeback` and `refunded` → canceled; anything else → pending. The amount and the currency are those of the order (`amount`, `payment_currency`). Zeros past the second digit after the point are dropped, and a fraction of a kopeck is an error |
| webhook | `X-Signature` has to be the hex HMAC-SHA256 of `<X-Timestamp>.<body>` by the signing secret. `payment.paid` names the payment, other events are ignored |
| refund | none |

Every request has an `X-Nonce` of its own. With `test` it has `X-Test-Mode: true` too.

## Errors

| Code | When |
|---|---|
| `bad_credentials` | HTTP 401 and 403 |
| `provider_unavailable` | HTTP 429 and 5xx, an answer of another form, no answer |
| `not_found` | HTTP 404 |
| `bad_request` | a forged or malformed notification, an id that is no payment's |
| `rollypay_order_exists` | the payment of this order is closed |
| `rollypay_http_<status>` | any other refusal of RollyPay |

The documentation does not give the shape of the list of payments, so an array and an object with an
array in it are both read. The time of a notification is not checked for age: the panel asks for the
status after each one, and that alone counts.
