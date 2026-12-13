package main

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/getmikan/marketplace/internal/adapter"
	"github.com/getmikan/marketplace/internal/catalog"
)

// tribute is the API of Tribute (https://wiki.tribute.tg/for-content-creators/api-documentation)
// for an author: the key goes in Api-Key. Tribute makes no invoices. A digital product has one
// price and one link, and a purchase of it names the buyer's Telegram account. So an invoice
// here is a product of the invoice's price, bought by the Telegram account the panel names
// (tg_id); Tribute's signed notification of the purchase pays it. Tribute has no call that
// reads a purchase back, so the adapter keeps the purchases it verified in memory (book.go)
// until the panel asks about their invoices.
type tribute struct {
	api      string
	hc       *http.Client
	manifest catalog.Manifest
	log      *slog.Logger
	book     *book
	now      func() time.Time
	started  time.Time
}

const (
	// warmup is how long after a start a purchase that matches no invoice the adapter knows of
	// is sent back to Tribute to be delivered again: the panel asks about every open invoice at
	// least every ten minutes, and that is how the adapter learns again of the ones made
	// before it started.
	warmup = 15 * time.Minute
	// pageSize and maxPages bound a listing of the products: 2000 of them.
	pageSize = 100
	maxPages = 20
)

var (
	// extRe is an external id of this adapter: <product id>.<buyer's Telegram id>.<payment id>.
	extRe = regexp.MustCompile(`^([0-9]{1,18})\.([0-9]{1,18})\.([0-9]{1,18})$`)
	// productsRe is the products setting: ids of digital products, comma-separated.
	productsRe = regexp.MustCompile(`^[0-9]{1,18}( *, *[0-9]{1,18})*$`)
	// codeRe is the error code Tribute answers a refusal with: error_not_found, no_access.
	codeRe = regexp.MustCompile(`^[a-z_]{1,40}$`)
)

func newTribute(api string, hc *http.Client, m catalog.Manifest, log *slog.Logger, now func() time.Time) *tribute {
	return &tribute{api: api, hc: hc, manifest: m, log: log, book: newBook(now), now: now, started: now()}
}

func (t *tribute) Info() adapter.Info {
	return adapter.Info{
		ID:           t.manifest.ID,
		Protocol:     t.manifest.Protocol,
		Version:      t.manifest.Version,
		Name:         t.manifest.Name,
		Currencies:   []string{"RUB", "USD", "EUR"},
		Capabilities: []string{adapter.CapWebhook, adapter.CapTelegramBuyer},
		Settings: []adapter.Setting{
			{Key: "api_key", Label: adapter.Text{"ru": "Ключ API", "en": "API key"}, Type: "string", Secret: true, Required: true, Pattern: `^[!-~]{1,200}$`},
			{Key: "products", Label: adapter.Text{"ru": "ID товаров через запятую (пусто: любые подходящие по цене)", "en": "Product IDs, comma-separated (empty: any of the price)"},
				Type: "string", Pattern: productsRe.String()},
		},
		Help: adapter.Text{
			"ru": "Ключ API — в Tribute: кабинет автора → «⋯» → Настройки → API-ключи → «Сгенерировать ключ». Там же укажите " +
				"адрес для вебхуков из панели. Tribute не выставляет счёт на сумму: создайте цифровой товар на каждую цену, " +
				"которую продаёт панель (тарифы и сроки, продление с устройствами, пакеты, устройства), покупатель оплатит его " +
				"в Tribute, и панель засчитает оплату по его Telegram. Способ работает в боте и Mini App, на сайте его нет; " +
				"цену со скидкой по промокоду через Tribute не оплатить.",
			"en": "The API key is in Tribute: the author dashboard → ⋯ → Settings → API keys → Generate key. Enter the " +
				"panel's notification URL there too. Tribute makes no invoices for a sum: create a digital product for every " +
				"price the panel sells at (plans and terms, renewals with devices, packages, devices); the buyer pays for it " +
				"in Tribute, and the panel counts the payment by their Telegram account. It works in the bot and the Mini " +
				"App, not on the website; a price with a promo code's discount cannot be paid through Tribute.",
		},
	}
}

// product is a product as GET /products and GET /products/{id} give it.
type product struct {
	ID       int64  `json:"id"`
	Type     string `json:"type"`     // digital | custom | physical
	Amount   int64  `json:"amount"`   // the price, in minor units
	Currency string `json:"currency"` // USD, EUR or RUB, in either case
	Status   string `json:"status"`   // pending | approved | rejected
	Link     string `json:"link"`     // in Telegram: https://t.me/tribute/app?startapp=p<id>
	WebLink  string `json:"webLink"`  // in a browser: https://web.tribute.tg/p/<id>
}

// forSale: a buyer can pay for it now.
func (p product) forSale() bool { return p.Type == "digital" && p.Status == "approved" }

// call sends one GET with the key; it is never kept or logged.
func (t *tribute) call(ctx context.Context, s adapter.Settings, path string, query url.Values, out any) error {
	u := t.api + path
	if len(query) > 0 {
		u += "?" + query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Api-Key", s.String("api_key"))
	req.Header.Set("Accept", "application/json")
	resp, err := t.hc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, adapter.MaxBody))
	if err != nil {
		return err
	}
	switch {
	case resp.StatusCode == http.StatusUnauthorized:
		return adapter.BadCredentials("Tribute refused the API key")
	case resp.StatusCode == http.StatusNotFound:
		return adapter.NotFound("Tribute has no such product")
	case resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500:
		return adapter.ProviderUnavailable(fmt.Sprintf("Tribute answered HTTP %d", resp.StatusCode))
	case resp.StatusCode/100 != 2:
		// {"error": "error_not_permitted", "message": "..."}: only the code is passed on.
		var e struct {
			Error string `json:"error"`
		}
		_ = json.Unmarshal(raw, &e)
		code := "http_" + strconv.Itoa(resp.StatusCode)
		if codeRe.MatchString(e.Error) {
			code = strings.TrimPrefix(e.Error, "error_")
		}
		return adapter.Refused("tribute_"+code, fmt.Sprintf("Tribute refused the request (HTTP %d, %s)", resp.StatusCode, code))
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return adapter.ProviderUnavailable("Tribute gave an unexpected answer")
	}
	return nil
}

// products lists the account's digital products, page by page.
func (t *tribute) products(ctx context.Context, s adapter.Settings) ([]product, error) {
	var all []product
	for page := 1; page <= maxPages; page++ {
		var res struct {
			Rows []product `json:"rows"`
			Meta struct {
				Total int `json:"total"`
			} `json:"meta"`
		}
		q := url.Values{"type": {"digital"}, "page": {strconv.Itoa(page)}, "size": {strconv.Itoa(pageSize)}}
		if err := t.call(ctx, s, "/products", q, &res); err != nil {
			return nil, err
		}
		all = append(all, res.Rows...)
		if len(res.Rows) < pageSize || len(all) >= res.Meta.Total {
			break
		}
	}
	return all, nil
}

// product reads one product: its price now.
func (t *tribute) product(ctx context.Context, s adapter.Settings, id int64) (product, error) {
	var p product
	if err := t.call(ctx, s, "/products/"+strconv.FormatInt(id, 10), nil, &p); err != nil {
		return p, err
	}
	if p.ID != id || p.Amount <= 0 || p.Currency == "" {
		return p, adapter.ProviderUnavailable("Tribute gave a product without a price")
	}
	return p, nil
}

// only is the products setting: the ids the admin lets the adapter sell, nil for any.
func only(s adapter.Settings) map[int64]bool {
	v := strings.TrimSpace(s.String("products"))
	if v == "" {
		return nil
	}
	ids := map[int64]bool{}
	for _, f := range strings.Split(v, ",") {
		if id, err := strconv.ParseInt(strings.TrimSpace(f), 10, 64); err == nil && id > 0 {
			ids[id] = true
		}
	}
	return ids
}

// Check lists the products, which takes the key and nothing else, and checks that the
// products the admin named are digital products of this account that can be bought.
func (t *tribute) Check(ctx context.Context, s adapter.Settings) error {
	ps, err := t.products(ctx, s)
	if err != nil {
		return err
	}
	ids := only(s)
	named := make([]int64, 0, len(ids))
	for id := range ids {
		named = append(named, id)
	}
	slices.Sort(named)
	for _, id := range named {
		if !slices.ContainsFunc(ps, func(p product) bool { return p.ID == id && p.forSale() }) {
			return adapter.BadSettings(fmt.Sprintf("product %d is not an approved digital product of this Tribute account", id))
		}
	}
	return nil
}

// pick is the product an invoice is paid with: approved, digital, of the invoice's price and
// currency, among the ones the admin named if they did; the oldest of several.
func pick(ps []product, ids map[int64]bool, amount int64, currency string) (product, bool) {
	var best product
	found := false
	for _, p := range ps {
		if !p.forSale() || p.Amount != amount || !strings.EqualFold(p.Currency, currency) || ids != nil && !ids[p.ID] {
			continue
		}
		if !found || p.ID < best.ID {
			best, found = p, true
		}
	}
	return best, found
}

// CreateInvoice finds the product of the invoice's price and gives its link: Tribute makes no
// invoice. The external id names the product, the buyer and the payment, so the same request
// gets the same invoice, and a restarted adapter learns of the invoice again when the panel
// asks about it. Nothing is made at Tribute, so a retry opens nothing twice.
func (t *tribute) CreateInvoice(ctx context.Context, r adapter.InvoiceRequest) (adapter.Invoice, error) {
	ps, err := t.products(ctx, r.Settings)
	if err != nil {
		return adapter.Invoice{}, err
	}
	p, ok := pick(ps, only(r.Settings), r.Amount, r.Currency)
	if !ok {
		return adapter.Invoice{}, adapter.Refused("tribute_no_product",
			fmt.Sprintf("Tribute has no approved digital product priced %s %s: create one", adapter.FormatMinor(r.Amount), r.Currency))
	}
	link := p.Link
	if !httpsURL(link) {
		link = p.WebLink
	}
	if !httpsURL(link) {
		return adapter.Invoice{}, adapter.ProviderUnavailable("Tribute gave no link to the product")
	}
	inv := invoice{product: p.ID, tg: r.TgID, payment: r.PaymentID}
	t.book.open(inv, p.Amount, strings.ToUpper(p.Currency))
	return adapter.Invoice{ExternalID: inv.ext(), PayURL: link}, nil
}

func httpsURL(s string) bool {
	u, err := url.Parse(s)
	return err == nil && u.Scheme == "https" && u.Host != ""
}

// Status: an invoice a verified purchase paid is paid, at the price its product has at
// Tribute now (the price it had when the invoice was made, if the product is gone); any other
// is pending. Tribute's link never ends, so an invoice is never canceled here: the panel
// expires it.
func (t *tribute) Status(ctx context.Context, s adapter.Settings, externalID string) (adapter.Status, error) {
	inv, ok := parseExt(externalID)
	if !ok {
		return adapter.Status{}, adapter.BadRequest("external_id is not a Tribute invoice")
	}
	e := t.book.learn(inv)
	if e.purchase == 0 {
		if e.currency == "" {
			// Learned again after a start: the price is asked once. Without it the answer
			// still stands, the panel reads the amount of a paid invoice only.
			if p, err := t.product(ctx, s, inv.product); err == nil {
				e.amount, e.currency = p.Amount, strings.ToUpper(p.Currency)
				t.book.price(inv, e.amount, e.currency)
			}
		}
		return adapter.Status{Status: adapter.StatusPending, Amount: e.amount, Currency: e.currency}, nil
	}
	p, err := t.product(ctx, s, inv.product)
	var ae *adapter.Error
	switch {
	case err == nil:
		e.amount, e.currency = p.Amount, strings.ToUpper(p.Currency)
	case errors.As(err, &ae) && ae.Code == adapter.CodeNotFound && e.currency != "":
		// Deleted after the purchase: the price it had when the invoice was made.
	case errors.As(err, &ae) && ae.Code == adapter.CodeNotFound:
		return adapter.Status{}, adapter.Refused("tribute_product_gone",
			fmt.Sprintf("Tribute no longer has product %d, which paid this invoice: settle it in the dashboard", inv.product))
	default:
		return adapter.Status{}, err
	}
	return adapter.Status{Status: adapter.StatusPaid, Amount: e.amount, Currency: e.currency}, nil
}

// Webhook checks trbt-signature, then gives a purchase of a digital product to the open
// invoice of its buyer for its product. Every other event (subscriptions, donations, physical
// orders, refunds) is ignored.
func (t *tribute) Webhook(_ context.Context, r adapter.WebhookRequest) (string, error) {
	if !validSignature(r.Settings.String("api_key"), r.Body, r.Headers.Get("Trbt-Signature")) {
		return "", adapter.BadRequest("the signature does not match the API key")
	}
	var ev struct {
		Name    string          `json:"name"`
		Payload json.RawMessage `json:"payload"`
	}
	if json.Unmarshal(r.Body, &ev) != nil || ev.Name == "" {
		return "", adapter.BadRequest("not a Tribute webhook")
	}
	if event(ev.Name) != "newdigitalproduct" {
		return "", nil
	}
	var p struct {
		Product  flexID `json:"product_id"`
		Purchase flexID `json:"purchase_id"`
		Buyer    flexID `json:"telegram_user_id"`
	}
	if json.Unmarshal(ev.Payload, &p) != nil || p.Product <= 0 || p.Purchase <= 0 {
		return "", adapter.BadRequest("a purchase without a product or a purchase id")
	}
	if ids := only(r.Settings); p.Buyer <= 0 || ids != nil && !ids[int64(p.Product)] {
		// No Telegram account to match, or a product the panel does not sell.
		return "", nil
	}
	if ext, ok := t.book.pay(int64(p.Purchase), int64(p.Buyer), int64(p.Product)); ok {
		return ext, nil
	}
	if t.now().Sub(t.started) < warmup {
		return "", adapter.ProviderUnavailable("the purchase matches no invoice the adapter knows of yet: it started lately, " +
			"and Tribute sends the purchase again")
	}
	t.log.Warn("tribute: a purchase matches no open invoice of its buyer", "purchase_id", int64(p.Purchase), "product_id", int64(p.Product))
	return "", nil
}

// event is a webhook's name without case and underscores: Tribute's documents write both
// new_digital_product and newDigitalProduct.
func event(name string) string { return strings.ToLower(strings.ReplaceAll(name, "_", "")) }

// validSignature checks trbt-signature: the HMAC-SHA256 of the raw body keyed with the API
// key, in hex, compared in constant time.
func validSignature(key string, body []byte, signature string) bool {
	if key == "" || signature == "" {
		return false
	}
	got, err := hex.DecodeString(strings.TrimSpace(signature))
	if err != nil {
		return false
	}
	m := hmac.New(sha256.New, []byte(key))
	m.Write(body)
	return hmac.Equal(got, m.Sum(nil))
}

// flexID takes an id as a JSON number or a string of digits; null leaves it 0.
type flexID int64

func (f *flexID) UnmarshalJSON(b []byte) error {
	if string(b) == "null" {
		return nil
	}
	var s string
	if err := json.Unmarshal(b, &s); err != nil {
		var n int64
		if err := json.Unmarshal(b, &n); err != nil {
			return err
		}
		*f = flexID(n)
		return nil
	}
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return err
	}
	*f = flexID(n)
	return nil
}

// parseExt reads an external id this adapter gave.
func parseExt(s string) (invoice, bool) {
	m := extRe.FindStringSubmatch(s)
	if m == nil {
		return invoice{}, false
	}
	var n [3]int64
	for i := range n {
		v, err := strconv.ParseInt(m[i+1], 10, 64)
		if err != nil || v <= 0 {
			return invoice{}, false
		}
		n[i] = v
	}
	return invoice{product: n[0], tg: n[1], payment: n[2]}, true
}
