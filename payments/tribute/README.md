# Tribute adapter

Payments through [Tribute](https://tribute.tg), the Telegram platform for creators: the
buyer pays in Tribute's Mini App by card, SBP, Wallet or Telegram Stars, as the author's
Tribute account allows. Protocol: [PROTOCOL.md](../../PROTOCOL.md). Image:
`ghcr.io/getmikan/adapter-tribute`. Currencies: RUB, USD, EUR. Needs panel 0.5.4.0 or later.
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
- a purchase pays the invoice of its buyer for its product, and the adapter keeps that **in
  memory** until the panel has asked about the invoice (see below). It keeps no settings.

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
| check | `GET /products?type=digital` with the key: 401 → `bad_credentials`. Every id in `products` must be an approved digital product of the account, else `bad_settings` |
| invoice | Needs `tg_id` (the shared server answers `bad_request` without it). Lists the digital products (up to 2000, 100 a page) and takes the oldest approved one of exactly the invoice's amount and currency (Tribute writes the currency in either case), among `products` if set; none → `tribute_no_product`. `pay_url` is the product's `link` (`t.me/tribute/app?startapp=p…`, opens in Telegram), or its `webLink`. The external id is `<product id>.<buyer's Telegram id>.<payment id>`: nothing is made at Tribute, so a retry gives the same invoice |
| webhook | `trbt-signature` must be the hex HMAC-SHA256 of the raw body keyed with the API key, else `bad_request`. `new_digital_product` (also spelled `newDigitalProduct`) with a `telegram_user_id` pays the newest unpaid invoice of that buyer for that product; the same `purchase_id` again pays the same invoice. Purchases of products outside `products`, and every other event (subscriptions, donations, physical orders, refunds) are ignored |
| status | An invoice a purchase paid → `paid`, with the product's price read from `GET /products/{id}` now (the price remembered at the invoice, if the product was deleted since; neither → `tribute_product_gone`). Any other → `pending` with the product's price. Tribute's link never expires, so the panel expires the invoice itself |
| refund | not supported (no `refund` capability): refund in Tribute's dashboard and settle the subscription in the panel |

Errors: 401 → `bad_credentials`; 404 → `not_found`; 429 and 5xx → `provider_unavailable`;
other refusals → `tribute_<Tribute's error code without error_>`, or `tribute_http_<status>`.

### What the adapter keeps in memory

Tribute has no call that reads a purchase back, so a notification is the only evidence of a
payment, unlike the other adapters, where a webhook is a hint the panel checks with
`/v1/status`. The adapter remembers the invoices it made or the panel asked about, and the
purchases that paid them, for 25 hours after the last request about them (at most 20000).
The panel asks about every open invoice at least every ten minutes, so a restarted adapter
learns of them again from the external ids. For 15 minutes after a start, a purchase that
matches no invoice it knows of yet is answered `provider_unavailable`, and Tribute delivers
it again later (it retries for about a day); after that such a purchase is logged as a
warning (its purchase and product ids) and ignored.

## Limitations

- **Telegram only.** Tribute ties a purchase to a Telegram account, so the panel does not
  offer the adapter in the web shop.
- **Exact prices only.** A price that no product has cannot be paid: the invoice fails with
  `tribute_no_product`, which the admin sees at the payment, and the buyer picks another
  method. The panel's promo codes do not apply to Tribute at all: it takes a discount only
  through a method that can refund (`promo_refund_unsupported`).
- **One product, one price.** Changing a product's price in Tribute changes what the open
  invoices of that product cost. The amount the panel checks is the product's price, not
  the sum in the notification: a discount the author gives in Tribute itself is theirs to
  give.
- **A purchase without an invoice is not credited.** A buyer who opens the product link
  outside the panel is in Tribute's dashboard only, and so is one who pays an invoice the
  adapter no longer remembers: the panel stops asking about an unpaid invoice when it
  expires it, after a day, and the adapter forgets it 25 hours later, or when it restarts.
  Until then a late purchase still pays the expired invoice, as the panel takes a paid
  status for it.
- **Several invoices of one product.** A purchase pays the buyer's newest unpaid invoice of
  that product; two purchases pay two invoices.
- Written against Tribute's public documentation and not yet checked against a live
  account.
