package main

import (
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
)

// noncesMax bounds the nonces kept: a stand under load runs for hours.
const noncesMax = 1 << 17

// rollyPay is the API of RollyPay: a nonce serves once, and an order has one payment.
type rollyPay struct {
	*provider
	nonces map[string]bool
}

const rollyPayForeignCard = "intl_card"

// rollyPayMethods are the methods of payment; without one the payer picks.
var rollyPayMethods = []string{"", "sbp", "card", rollyPayForeignCard, "crypto"}

func newRollyPay() *provider {
	p := &rollyPay{nonces: map[string]bool{}}
	p.provider = &provider{
		name: "rollypay", host: "rollypay.io", needs: []string{"api_key", "signing_secret"}, signer: "signing_secret",
		newID: func() string { return "pay_" + newUUID() },
		words: words{open: "created", paid: "paid", canceled: "canceled", refunded: "refunded"}, takes: typeJSON,
		routes: map[string]handler{
			"GET /api/v1/terminals":     p.terminals,
			"POST /api/v1/payments":     p.pay,
			"GET /api/v1/payments":      p.ofOrder,
			"GET /api/v1/payments/{id}": p.payment,
		},
		known:    p.isKnown,
		stranger: rollyPayError(http.StatusUnauthorized, "invalid key or nonce already used"),
		lost:     rollyPayError(http.StatusNotFound, "not found"),
		notice:   rollyPayNotice,
	}
	return p.provider
}

func rollyPayError(status int, text string) answer {
	return answer{status: status, body: object{"error": text}}
}

func (p *rollyPay) isKnown(r *http.Request) bool {
	nonce := r.Header.Get("X-Nonce")
	if r.Header.Get("X-API-Key") != p.shop.Credentials["api_key"] || nonce == "" || p.nonces[nonce] {
		return false
	}
	if len(p.nonces) == noncesMax {
		clear(p.nonces)
	}
	p.nonces[nonce] = true
	return true
}

func (p *rollyPay) terminals(*http.Request, []byte) answer {
	return ok([]object{{"id": "d290f1ee-6c54-4b01-90e6-d701748f0851"}})
}

func (p *rollyPay) pay(_ *http.Request, body []byte) answer {
	var in struct {
		Order       string `json:"order_id"`
		Amount      string `json:"amount"`
		Currency    string `json:"payment_currency"`
		Method      string `json:"payment_method"`
		Description string `json:"description"`
	}
	switch {
	case json.Unmarshal(body, &in) != nil || in.Order == "" || !amountRe.MatchString(in.Amount):
		return rollyPayError(http.StatusBadRequest, "order_id and amount are required")
	case !slices.Contains(rollyPayMethods, in.Method) || tooLong(in.Description, descriptionMax):
		return rollyPayError(http.StatusBadRequest, "payment_method or description is invalid")
	case in.Currency != "RUB" && !(in.Currency == "EUR" && in.Method == rollyPayForeignCard):
		return rollyPayError(http.StatusBadRequest, "payment_currency is RUB, or EUR by a foreign card")
	case p.bills.ofOrder(in.Order) != nil:
		return rollyPayError(http.StatusConflict, "order_id already exists")
	}
	return ok(rollyPayPayment(*p.create(in.Order, in.Amount, in.Currency)))
}

func (p *rollyPay) ofOrder(r *http.Request, _ []byte) answer {
	found := []object{}
	if b := p.bills.ofOrder(r.URL.Query().Get("order_id")); b != nil {
		found = append(found, rollyPayPayment(*b))
	}
	return ok(object{"items": found, "total": len(found)})
}

func (p *rollyPay) payment(r *http.Request, _ []byte) answer {
	b := p.bills.byID[r.PathValue("id")]
	if b == nil {
		return rollyPayError(http.StatusNotFound, "not found")
	}
	return ok(rollyPayPayment(*b))
}

func rollyPayPayment(b bill) object {
	return object{"payment_id": b.ID, "order_id": b.Order, "status": b.Status, "pay_url": "https://pay.rollypay.io/pay/" + b.ID,
		"amount": b.Amount, "payment_currency": b.Currency}
}

func rollyPayNotice(shop account, b bill) (notice, bool) {
	if b.Status == "created" {
		return notice{}, false
	}
	n, made := jsonNotice(object{"event_type": "payment." + b.Status, "payment_id": b.ID, "order_id": b.Order, "status": b.Status,
		"amount": b.Amount, "currency": b.Currency})
	at := strconv.FormatInt(b.Changed.Unix(), 10)
	n.header.Set("X-Timestamp", at)
	n.header.Set("X-Signature", rollyPayMAC(shop.Credentials["signing_secret"], at, n.body))
	return n, made
}

// rollyPayMAC is over "<timestamp>.<body>".
func rollyPayMAC(secret, at string, body []byte) string {
	return hmacSHA256([]byte(secret), append([]byte(at+"."), body...))
}
