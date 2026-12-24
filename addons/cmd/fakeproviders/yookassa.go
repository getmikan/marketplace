package main

import (
	"encoding/json"
	"math/big"
	"net/http"
	"net/netip"
	"strings"
	"time"
)

// yooKassa is the API of YooKassa: Basic of the shop and its key, and an Idempotence-Key that gives
// the same payment or refund again.
type yooKassa struct {
	*provider
	payments map[string]yooKassaOnce // by Idempotence-Key
	refunds  map[string]yooKassaOnce
}

// yooKassaOnce is what a request with an Idempotence-Key made. The key is of that request alone: with
// another body it is refused.
type yooKassaOnce struct{ body, id string }

// yooKassaTextMax is how many characters a description has.
const yooKassaTextMax = 128

type yooKassaAmount struct {
	Value    string `json:"value"`
	Currency string `json:"currency"`
}

func newYooKassa(from netip.Addr) *provider {
	y := &yooKassa{payments: map[string]yooKassaOnce{}, refunds: map[string]yooKassaOnce{}}
	y.provider = &provider{
		name: "yookassa", host: "api.yookassa.ru", needs: []string{"shop_id", "secret_key"}, newID: newUUID,
		words: words{open: "pending", paid: "succeeded", canceled: "canceled", refunded: "succeeded"}, takes: typeJSON,
		routes: map[string]handler{
			"GET /v3/me":            y.me,
			"POST /v3/payments":     y.pay,
			"GET /v3/payments/{id}": y.payment,
			"POST /v3/refunds":      y.refund,
		},
		known: func(r *http.Request) bool {
			user, key, _ := r.BasicAuth()
			return user == y.shop.Credentials["shop_id"] && key == y.shop.Credentials["secret_key"]
		},
		stranger: yooKassaError(http.StatusUnauthorized, "invalid_credentials", ""),
		lost:     yooKassaError(http.StatusNotFound, "not_found", ""),
		notice:   yooKassaNotice,
	}
	if from.IsValid() {
		y.sender = newSender(from)
	}
	return y.provider
}

func yooKassaError(status int, code, parameter string) answer {
	body := object{"type": "error", "id": newUUID(), "code": code, "description": "the fake of YooKassa refuses it"}
	if parameter != "" {
		body["parameter"] = parameter
	}
	return answer{status: status, body: body}
}

func (y *yooKassa) me(*http.Request, []byte) answer {
	return ok(object{"account_id": y.shop.Credentials["shop_id"], "status": "enabled", "test": false})
}

func (y *yooKassa) pay(r *http.Request, body []byte) answer {
	var in struct {
		Amount       yooKassaAmount `json:"amount"`
		Capture      bool           `json:"capture"`
		Description  string         `json:"description"`
		Confirmation struct {
			Type      string `json:"type"`
			ReturnURL string `json:"return_url"`
		} `json:"confirmation"`
		Metadata struct {
			Payment string `json:"mikan_payment_id"`
		} `json:"metadata"`
	}
	key := r.Header.Get("Idempotence-Key")
	switch {
	case key == "":
		return yooKassaError(http.StatusBadRequest, "invalid_request", "Idempotence-Key")
	case json.Unmarshal(body, &in) != nil || !amountRe.MatchString(in.Amount.Value) || in.Amount.Currency == "":
		return yooKassaError(http.StatusBadRequest, "invalid_request", "amount")
	case in.Confirmation.Type != "redirect" || in.Confirmation.ReturnURL == "":
		return yooKassaError(http.StatusBadRequest, "invalid_request", "confirmation")
	case !in.Capture:
		// YooKassa would hold the money until somebody takes it, and nobody here does.
		return yooKassaError(http.StatusBadRequest, "invalid_request", "capture")
	case tooLong(in.Description, yooKassaTextMax):
		return yooKassaError(http.StatusBadRequest, "invalid_request", "description")
	}
	if made, again := y.payments[key]; again && made.body != string(body) {
		return yooKassaError(http.StatusBadRequest, "invalid_request", "Idempotence-Key")
	} else if again {
		return ok(yooKassaPayment(*y.bills.byID[made.id]))
	}
	b := y.create(in.Metadata.Payment, in.Amount.Value, in.Amount.Currency)
	y.payments[key] = yooKassaOnce{string(body), b.ID}
	return ok(yooKassaPayment(*b))
}

func (y *yooKassa) payment(r *http.Request, _ []byte) answer {
	b := y.bills.byID[r.PathValue("id")]
	if b == nil {
		return yooKassaError(http.StatusNotFound, "not_found", "")
	}
	return ok(yooKassaPayment(*b))
}

// refund gives back once for an Idempotence-Key, and never more than was paid: a stand sees a
// refund made twice in the refunded sum of the bill.
func (y *yooKassa) refund(r *http.Request, body []byte) answer {
	var in struct {
		Amount  yooKassaAmount `json:"amount"`
		Payment string         `json:"payment_id"`
	}
	key := r.Header.Get("Idempotence-Key")
	switch {
	case key == "":
		return yooKassaError(http.StatusBadRequest, "invalid_request", "Idempotence-Key")
	case json.Unmarshal(body, &in) != nil || !amountRe.MatchString(in.Amount.Value):
		return yooKassaError(http.StatusBadRequest, "invalid_request", "amount.value")
	}
	if made, again := y.refunds[key]; again && made.body != string(body) {
		return yooKassaError(http.StatusBadRequest, "invalid_request", "Idempotence-Key")
	} else if again {
		return ok(yooKassaRefund(made.id, in.Payment, in.Amount))
	}
	b := y.bills.byID[in.Payment]
	if b == nil || b.Status != y.words.paid {
		return yooKassaError(http.StatusBadRequest, "invalid_request", "payment_id")
	}
	total := new(big.Rat).Add(sum(b.Refunded), sum(in.Amount.Value))
	if in.Amount.Currency != b.Currency || total.Cmp(sum(b.Amount)) > 0 {
		return yooKassaError(http.StatusBadRequest, "invalid_request", "amount.value")
	}
	b.Refunded, b.Changed = total.FloatString(2), y.now()
	made := yooKassaOnce{string(body), y.newID()}
	y.refunds[key] = made
	return ok(yooKassaRefund(made.id, b.ID, in.Amount))
}

func yooKassaRefund(id, payment string, amount yooKassaAmount) object {
	return object{"id": id, "status": "succeeded", "payment_id": payment, "amount": amount}
}

// sum is a sum of amountRe, zero for none.
func sum(amount string) *big.Rat {
	if n, ok := new(big.Rat).SetString(amount); ok {
		return n
	}
	return new(big.Rat)
}

func yooKassaPayment(b bill) object {
	paid := b.Status == "succeeded" || b.Status == "waiting_for_capture"
	return object{"id": b.ID, "status": b.Status, "amount": yooKassaAmount{Value: b.Amount, Currency: b.Currency},
		"confirmation": object{"type": "redirect", "confirmation_url": "https://yoomoney.ru/checkout/payments/v2/contract?orderId=" + b.ID},
		"created_at":   b.Changed.UTC().Format(time.RFC3339Nano), "paid": paid, "refundable": b.Status == "succeeded", "test": false}
}

// yooKassaNotice is signed by nothing: YooKassa is told by the address it comes from.
func yooKassaNotice(_ account, b bill) (notice, bool) {
	event, about := "payment."+b.Status, yooKassaPayment(b)
	switch {
	case b.Refunded != "":
		event = "refund.succeeded"
		about = yooKassaRefund("rf-"+b.ID, b.ID, yooKassaAmount{Value: b.Refunded, Currency: b.Currency})
	case b.Status == "pending":
		return notice{}, false
	}
	return jsonNotice(object{"type": "notification", "event": event, "object": about})
}

// jsonNotice is a notification with a JSON body and no signature yet.
func jsonNotice(body any) (notice, bool) {
	encoded, err := json.Marshal(body)
	return notice{header: http.Header{"Content-Type": {typeJSON}}, body: encoded}, err == nil
}

// jsonNumber writes a sum as a JSON number: digits as they are, without the zeros in front.
func jsonNumber(amount string) json.Number {
	trimmed := strings.TrimLeft(amount, "0")
	if trimmed == "" || trimmed[0] == '.' {
		trimmed = "0" + trimmed
	}
	return json.Number(trimmed)
}
