# Tribute adapter

Payments through [Tribute](https://tribute.tg), the Telegram platform for creators: the
buyer pays in Tribute's Mini App by card, SBP, Wallet or Telegram Stars, as the author's
Tribute account allows. Contract: [addons/payments/README.md](../README.md). Image:
`ghcr.io/getmikan/adapter-tribute`. Currencies: RUB, USD, EUR.
API base: `https://tribute.tg/api/v1`, documented in
[Tribute's wiki](https://wiki.tribute.tg/for-content-creators/api-documentation).

Tribute's API makes no invoices: a digital product has one price and one link, and the only
word of a purchase is Tribute's signed notification, which names the buyer's Telegram
account. So:

- the admin creates a **digital product for every price** the panel sells at, and the
  adapter pays an invoice with the product of its price;
- the adapter has the `telegram_buyer` capability: the panel sends the buyer's Telegram id
  with every invoice and offers Tribute **in the bot and the Mini App only**, not in the web
  shop, where a buyer may have no Telegram account;
- a purchase pays the invoice of its buyer for its product, and the adapter keeps both in
  its book (see below).

## Settings

| key | | where |
|---|---|---|
| `api_key` | secret | Tribute: the author dashboard → ⋯ → Settings → API keys → Generate key |
| `products` | optional | ids of the digital products the panel may sell, comma-separated; empty: any approved digital product of the price |

In the same API keys section, enter the notification URL the panel shows for this adapter.
Then create the digital products: one per price of the panel's shop (each plan and term,
each renewal with devices, each package and device price), in the currency of the shop, and
wait until Tribute approves them. Tribute bounds a digital product's price (₽100 to
₽100,000 in roubles).

## Behaviour

| | |
|---|---|
| check | `GET /products?type=digital` with the key: 401 → `bad_credentials` at `api_key`. Every id in `products` must be an approved digital product of the account, else `bad_settings` at `products` |
| invoice | Lists the digital products (up to 2000, 100 a page) and takes the oldest approved one of exactly the invoice's amount and currency (Tribute writes the currency in either case), among `products` if set; none → `tribute_no_product`. `pay_url` is the product's `link` (`t.me/tribute/app?startapp=p…`, opens in Telegram), or its `webLink`. The external id is `<product id>.<buyer's Telegram id>.<payment id>`: nothing is made at Tribute, so a retry gives the same invoice |
| webhook | The panel checks `trbt-signature`, the HMAC-SHA256 of the body keyed with the API key; another one → `bad_request`. `new_digital_product` (also spelled `newDigitalProduct`) with a `telegram_user_id` pays the newest unpaid invoice of that buyer for that product; the same `purchase_id` again pays the same invoice. Purchases without an invoice of products outside `products`, and every other event (subscriptions, donations, physical orders, refunds) are ignored |
| status | An invoice a purchase paid → `paid`, with the product's price read from `GET /products/{id}` now (the price remembered at the invoice, if the product was deleted since; neither → `tribute_product_gone`). Any other → `pending` with the product's price. Tribute's link never expires, so the panel expires the invoice itself |
| refund | not supported (no `refund` capability): refund in Tribute's dashboard and settle the subscription in the panel |

Errors: 401 → `bad_credentials`; 404 → `not_found`; 429, 5xx, a redirect and nonsense →
`provider_unavailable`; other refusals → `tribute_<Tribute's error code without error_>`, or
`tribute_http_<status>`.

### The book

Tribute has no call that reads a purchase back, so a notification is the only evidence of a
payment, unlike the other adapters, where it is a hint the panel checks by a status. The adapter
keeps every invoice in the store of its installation, with the purchase that paid it:

```
inv/<buyer's Telegram id>/<product id>/<payment id, 19 digits>
{"amount": 19900, "currency": "RUB", "purchase": 0}
```

- A value lives for 49 hours: the day the panel waits for a payment, and 25 hours for a late
  one. A purchase starts them anew, so that it is known when Tribute tells of it again.
- A purchase and its invoice are one value, written over the version that was read. Two
  purchases at once pay two invoices, and no crash leaves a purchase without its invoice.
- The status of an invoice the book does not have puts it there. So the adapter learns of the
  invoices opened on protocol v1.
- The panel does not get every invoice in the book: a buyer who closes the Mini App while one is
  made leaves it there, and the payment has failed. So with the first status of a paid invoice
  the value gets `"pays": <payment id>`. A purchase without it for 15 minutes was given to an
  invoice the panel does not have. It then pays another open invoice of the buyer for that product
  at the same price, the first the panel asks about, and `pays` names that payment. The journal has
  a warning with the purchase id.
- For 15 minutes after a start a purchase that matches no invoice is answered
  `provider_unavailable`, and Tribute delivers it again later (it retries for about a day): by
  then the panel has asked about every open invoice. After that such a purchase is logged as a
  warning (its purchase and product ids) and ignored.
- `provider_unavailable` also goes out when the store has no room or does not answer: the
  purchase comes again.

### Other than on protocol v1

- The book is in the store and not in memory: a restart loses nothing.
- A purchase is not lost with an invoice the panel never got.
- An open invoice whose price Tribute does not give is `pending` for 0 RUB; v1 left the currency
  empty, which the contract does not take. The panel reads the amount of a paid invoice only.
- A purchase of a product the admin has taken out of `products` still pays the invoice opened
  before that. v1 ignored it, and the buyer's money was gone.

## Limitations

- **Telegram only.** Tribute ties a purchase to a Telegram account, so the panel does not
  offer the adapter in the web shop.
- **Exact prices only.** A price that no product has cannot be paid: the invoice fails with
  `tribute_no_product`, which the admin sees at the payment, and the buyer picks another
  method. The panel's promo codes do not apply to Tribute at all: it takes a discount only
  through a method that can refund.
- **One product, one price.** Changing a product's price in Tribute changes what the open
  invoices of that product cost. The amount the panel checks is the product's price, not
  the sum in the notification: a discount the author gives in Tribute itself is theirs to
  give.
- **A purchase without an invoice is not credited.** A buyer who opens the product link
  outside the panel is in Tribute's dashboard only, and so is one who pays two days after the
  invoice was made. Until then a late purchase still pays the expired invoice, as the panel
  takes a paid status for it.
- **Several invoices of one product.** A purchase pays the buyer's newest unpaid invoice of
  that product; two purchases pay two invoices.
- Written against Tribute's public documentation and not yet checked against a live
  account.
