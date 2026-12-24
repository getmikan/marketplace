package main

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
)

// cryptoBot is Crypto Pay of @CryptoBot. The main net and the test net are two providers: an
// application, its token and its invoices are of one of them.
type cryptoBot struct{ *provider }

func newCryptoBot(name, host string) *provider {
	c := &cryptoBot{}
	c.provider = &provider{
		name: name, host: host, needs: []string{"token"}, signer: "token", newID: numbers(),
		words: words{open: "active", paid: "paid", canceled: "expired"},
		routes: map[string]handler{
			"POST /api/getMe":         c.getMe,
			"POST /api/createInvoice": c.createInvoice,
			"POST /api/getInvoices":   c.getInvoices,
		},
		known: func(r *http.Request) bool {
			return r.Header.Get("Crypto-Pay-API-Token") == c.shop.Credentials["token"]
		},
		stranger: cryptoBotError(http.StatusUnauthorized, "UNAUTHORIZED"),
		lost:     cryptoBotError(http.StatusNotFound, "METHOD_NOT_FOUND"),
		notice:   cryptoBotNotice,
	}
	return c.provider
}

func cryptoBotError(status int, name string) answer {
	return answer{status: status, body: object{"ok": false, "error": object{"code": status, "name": name}}}
}

func cryptoBotResult(result any) answer { return ok(object{"ok": true, "result": result}) }

func (c *cryptoBot) getMe(*http.Request, []byte) answer {
	return cryptoBotResult(object{"app_id": 1, "name": "mikan", "payment_processing_bot_username": "CryptoBot"})
}

func (c *cryptoBot) createInvoice(_ *http.Request, body []byte) answer {
	var in struct {
		Type    string `json:"currency_type"`
		Fiat    string `json:"fiat"`
		Amount  string `json:"amount"`
		Payload string `json:"payload"`
	}
	switch {
	case json.Unmarshal(body, &in) != nil || !amountRe.MatchString(in.Amount):
		return cryptoBotError(http.StatusBadRequest, "AMOUNT_INVALID")
	case in.Type != "fiat" || in.Fiat == "":
		return cryptoBotError(http.StatusBadRequest, "FIAT_INVALID")
	}
	return cryptoBotResult(cryptoBotInvoice(*c.create(in.Payload, in.Amount, in.Fiat)))
}

func (c *cryptoBot) getInvoices(_ *http.Request, body []byte) answer {
	var in struct {
		IDs    string `json:"invoice_ids"`
		Status string `json:"status"`
		Count  int    `json:"count"`
	}
	if json.Unmarshal(body, &in) != nil {
		return cryptoBotError(http.StatusBadRequest, "PARAMS_INVALID")
	}
	if in.Count == 0 {
		in.Count = 100
	}
	ids := strings.Split(in.IDs, ",")
	items := []object{}
	// The newest first, as Crypto Pay lists them.
	for _, b := range slices.Backward(c.bills.list) {
		if len(items) < in.Count && (in.IDs == "" || slices.Contains(ids, b.ID)) && (in.Status == "" || in.Status == b.Status) {
			items = append(items, cryptoBotInvoice(*b))
		}
	}
	return cryptoBotResult(object{"items": items})
}

func cryptoBotInvoice(b bill) object {
	return object{"invoice_id": idNumber(b.ID), "hash": "IV" + b.ID, "currency_type": "fiat", "status": b.Status, "fiat": b.Currency, "amount": b.Amount,
		"payload": b.Order, "bot_invoice_url": "https://t.me/CryptoBot?start=IV" + b.ID,
		"web_app_invoice_url": "https://t.me/CryptoBot/app?startapp=invoice-IV" + b.ID}
}

// idNumber is an id of numbers.
func idNumber(id string) int64 {
	n, _ := strconv.ParseInt(id, 10, 64) // numbers makes no other
	return n
}

// cryptoBotNotice tells of a paid invoice: Crypto Pay has no other update.
func cryptoBotNotice(shop account, b bill) (notice, bool) {
	if b.Status != "paid" {
		return notice{}, false
	}
	n, made := jsonNotice(object{"update_id": idNumber(b.ID), "update_type": "invoice_paid",
		"request_date": b.Changed.UTC().Format(time.RFC3339Nano), "payload": cryptoBotInvoice(b)})
	n.header.Set("Crypto-Pay-Api-Signature", cryptoBotMAC(shop.Credentials["token"], n.body))
	return n, made
}

// cryptoBotMAC is keyed with the SHA-256 of the token.
func cryptoBotMAC(token string, body []byte) string {
	key := sha256.Sum256([]byte(token))
	return hmacSHA256(key[:], body)
}

func hmacSHA256(key, data []byte) string {
	m := hmac.New(sha256.New, key)
	m.Write(data)
	return hex.EncodeToString(m.Sum(nil))
}
