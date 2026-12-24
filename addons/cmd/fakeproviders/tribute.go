package main

import (
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
)

// pageMax is the longest page of products Tribute gives.
const pageMax = 100

// tribute is the API of Tribute for an author. It makes no invoices: a shop has products, and what
// is paid is a purchase of one by a Telegram account.
type tribute struct {
	*provider
	products []product
}

// product is a product as Tribute gives it; the stand puts them on the shelf in the same form.
type product struct {
	ID       int64  `json:"id"`
	Type     string `json:"type"`
	Amount   int64  `json:"amount"` // in minor units
	Currency string `json:"currency"`
	Status   string `json:"status"`
	Link     string `json:"link"`
	WebLink  string `json:"webLink"`
}

func newTribute() *provider {
	t := &tribute{}
	t.provider = &provider{
		name: "tribute", host: "tribute.tg", needs: []string{"api_key"}, signer: "api_key", newID: numbers(),
		words: words{paid: "paid", refunded: "refunded"},
		routes: map[string]handler{
			"GET /api/v1/products":      t.list,
			"GET /api/v1/products/{id}": t.product,
		},
		known:    func(r *http.Request) bool { return r.Header.Get("Api-Key") == t.shop.Credentials["api_key"] },
		stranger: tributeError(http.StatusUnauthorized, "no_access", "Invalid API key"),
		lost:     tributeError(http.StatusNotFound, "error_not_found", "Not found"),
		notice:   t.purchaseNotice,
		controls: map[string]func([]byte) (any, error){
			"PUT /tribute/products":   t.setProducts,
			"POST /tribute/purchases": t.buy,
		},
	}
	return t.provider
}

func tributeError(status int, code, text string) answer {
	return answer{status: status, body: object{"error": code, "message": text}}
}

func (t *tribute) list(r *http.Request, _ []byte) answer {
	q := r.URL.Query()
	page, pageErr := strconv.Atoi(q.Get("page"))
	size, sizeErr := strconv.Atoi(q.Get("size"))
	if pageErr != nil || sizeErr != nil || page < 1 || size < 1 || size > pageMax {
		return tributeError(http.StatusBadRequest, "error_bad_request", "bad page")
	}
	all := []product{}
	for _, p := range t.products {
		if q.Get("type") == "" || p.Type == q.Get("type") {
			all = append(all, p)
		}
	}
	rows := []product{}
	// Compared before it is multiplied: a page can be any int.
	if page <= len(all)/size+1 {
		from := min((page-1)*size, len(all))
		rows = all[from:min(from+size, len(all))]
	}
	return ok(object{"rows": rows, "meta": object{"total": len(all), "offset": page, "limit": size}})
}

func (t *tribute) product(r *http.Request, _ []byte) answer {
	if p, found := t.find(r.PathValue("id")); found {
		return ok(p)
	}
	return tributeError(http.StatusNotFound, "error_not_found", "Product not found")
}

func (t *tribute) find(id string) (product, bool) {
	i := slices.IndexFunc(t.products, func(p product) bool { return strconv.FormatInt(p.ID, 10) == id })
	if i < 0 {
		return product{}, false
	}
	return t.products[i], true
}

func (t *tribute) setProducts(body []byte) (any, error) {
	var products []product
	if err := parse(body, &products); err != nil {
		return nil, err
	}
	for _, p := range products {
		if p.ID <= 0 || p.Amount < 0 {
			return nil, refuse(http.StatusBadRequest, "a product has an id and a price in minor units")
		}
	}
	t.products = products
	return object{}, nil
}

// buy pays for a product at the price it has now.
func (t *tribute) buy(body []byte) (any, error) {
	var in struct {
		Product int64 `json:"product_id"`
		Buyer   int64 `json:"telegram_user_id"`
	}
	if err := parse(body, &in); err != nil {
		return nil, err
	}
	p, found := t.find(strconv.FormatInt(in.Product, 10))
	if !found || in.Buyer <= 0 {
		return nil, refuse(http.StatusBadRequest, "want the product_id of a product and a telegram_user_id")
	}
	b := t.create("", minorUnits(p.Amount), p.Currency)
	b.Status, b.Closed, b.Product, b.Buyer = t.words.paid, true, p.ID, in.Buyer
	return *b, nil
}

// minorUnits writes a price as the other providers do: 19900 is 199.00.
func minorUnits(n int64) string {
	digits := strconv.FormatInt(n, 10)
	if short := 3 - len(digits); short > 0 {
		digits = strings.Repeat("0", short) + digits
	}
	return digits[:len(digits)-2] + "." + digits[len(digits)-2:]
}

func (t *tribute) purchaseNotice(shop account, b bill) (notice, bool) {
	event, at := "new_digital_product", b.Changed.UTC().Format(time.RFC3339Nano)
	if b.Refunded != "" {
		event = "digital_product_refunded"
	}
	amount, _ := strconv.ParseInt(strings.Replace(b.Amount, ".", "", 1), 10, 64) // minorUnits wrote it
	n, made := jsonNotice(object{"name": event, "created_at": at, "sent_at": at, "payload": object{
		"product_id": b.Product, "product_name": "VPN", "amount": amount, "currency": strings.ToLower(b.Currency), "purchase_id": idNumber(b.ID),
		"transaction_id": idNumber(b.ID), "purchase_created_at": at, "user_id": 31, "trb_user_id": "trb-31", "telegram_user_id": b.Buyer, "telegram_username": "buyer"}})
	n.header.Set("Trbt-Signature", hmacSHA256([]byte(shop.Credentials["api_key"]), n.body))
	return n, made
}
