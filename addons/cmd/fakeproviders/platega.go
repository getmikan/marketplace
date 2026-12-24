package main

import (
	"encoding/json"
	"net/http"
)

// platega is the API of Platega. Its notifications carry the key itself, X-Secret, not a signature.
type platega struct{ *provider }

func newPlatega() *provider {
	p := &platega{}
	p.provider = &provider{
		name: "platega", host: "app.platega.io", needs: []string{"merchant_id", "secret"}, signer: "secret", newID: newUUID,
		words: words{open: "PENDING", paid: "CONFIRMED", canceled: "CANCELED", refunded: "CHARGEBACKED"},
		routes: map[string]handler{
			"POST /v2/transaction/process": p.process(false),
			"POST /transaction/process":    p.process(true),
			"GET /transaction/{id}":        p.transaction,
		},
		known: func(r *http.Request) bool {
			return r.Header.Get("X-MerchantId") == p.shop.Credentials["merchant_id"] && r.Header.Get("X-Secret") == p.shop.Credentials["secret"]
		},
		stranger: answer{status: http.StatusUnauthorized},
		lost:     answer{status: http.StatusNotFound},
		notice:   plategaNotice,
	}
	return p.provider
}

// process opens a transaction: with a method at the old path, for the payer to choose at the new one.
func (p *platega) process(withMethod bool) handler {
	return func(_ *http.Request, body []byte) answer {
		var in struct {
			Order   string `json:"orderId"`
			Method  *int   `json:"paymentMethod"`
			Return  string `json:"return"`
			Details struct {
				Amount   json.Number `json:"amount"`
				Currency string      `json:"currency"`
			} `json:"paymentDetails"`
		}
		if json.Unmarshal(body, &in) != nil || !amountRe.MatchString(in.Details.Amount.String()) || in.Details.Currency == "" ||
			in.Return == "" || (in.Method != nil) != withMethod {
			return answer{status: http.StatusBadRequest, body: object{"message": "the fake of Platega refuses the transaction"}}
		}
		b := p.create(in.Order, in.Details.Amount.String(), in.Details.Currency)
		return ok(object{"transactionId": b.ID, "status": b.Status, "url": "https://pay.platega.io/?id=" + b.ID})
	}
}

func (p *platega) transaction(r *http.Request, _ []byte) answer {
	b := p.bills.byID[r.PathValue("id")]
	if b == nil {
		return answer{status: http.StatusNotFound}
	}
	return ok(object{"id": b.ID, "status": b.Status, "paymentDetails": object{"amount": jsonNumber(b.Amount), "currency": b.Currency}, "payload": b.Order})
}

func plategaNotice(shop account, b bill) (notice, bool) {
	if b.Status == "PENDING" {
		return notice{}, false
	}
	n, made := jsonNotice(object{"id": b.ID, "amount": jsonNumber(b.Amount), "currency": b.Currency, "status": b.Status, "paymentMethod": 2})
	n.header.Set("X-MerchantId", shop.Credentials["merchant_id"])
	n.header.Set("X-Secret", shop.Credentials["secret"])
	return n, made
}
