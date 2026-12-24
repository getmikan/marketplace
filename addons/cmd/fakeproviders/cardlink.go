package main

import (
	"crypto/md5" //nolint:gosec // Cardlink signs its postbacks with MD5
	"encoding/hex"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// cardlink is the API of Cardlink. A credential shop_domain is not of the adapter's form: with it the
// shop takes return URLs on that domain alone, as a real one does.
type cardlink struct{ *provider }

func newCardlink() *provider {
	c := &cardlink{}
	c.provider = &provider{
		name: "cardlink", host: "cardlink.link", needs: []string{"api_token", "shop_id"}, signer: "api_token",
		newID: func() string { return strings.ReplaceAll(newUUID(), "-", "")[:16] },
		words: words{open: "NEW", paid: "SUCCESS", canceled: "FAIL", refunded: "SUCCESS"},
		routes: map[string]handler{
			"GET /api/v1/merchant/balance": c.balance,
			"POST /api/v1/bill/create":     c.createBill,
			"GET /api/v1/bill/status":      c.status,
		},
		known: func(r *http.Request) bool {
			return r.Header.Get("Authorization") == "Bearer "+c.shop.Credentials["api_token"]
		},
		stranger: answer{status: http.StatusUnauthorized, body: object{"message": "Unauthenticated."}},
		lost:     answer{status: http.StatusNotFound, body: object{"message": "Not found"}},
		notice:   cardlinkNotice,
	}
	return c.provider
}

// cardlinkRefusal is how Cardlink says no: 403 whatever the reason.
func cardlinkRefusal(key string) answer {
	return answer{status: http.StatusForbidden, body: object{"success": false, "message": "api:error." + key}}
}

func cardlinkInvalid(field, text string) answer {
	return answer{status: http.StatusUnprocessableEntity, body: object{"message": text, "errors": object{field: []string{text}}}}
}

func (c *cardlink) balance(*http.Request, []byte) answer {
	return ok(object{"success": "true", "balances": []object{{"currency": "RUB",
		"balance_available": "93988.37000000", "balance_locked": "0.00000000", "balance_hold": "0.00000000"}}})
}

func (c *cardlink) createBill(r *http.Request, body []byte) answer {
	form, err := url.ParseQuery(string(body))
	switch {
	case err != nil || r.Header.Get("Content-Type") != "application/x-www-form-urlencoded":
		return cardlinkInvalid("amount", "The body must be a form.")
	case form.Get("shop_id") != c.shop.Credentials["shop_id"]:
		return cardlinkRefusal("shop_not_found")
	case !amountRe.MatchString(form.Get("amount")):
		return cardlinkInvalid("amount", "The amount must be a number.")
	}
	for _, field := range []string{"success_url", "fail_url", "return_url"} {
		if form.Has(field) && !c.takes(form.Get(field)) {
			return cardlinkInvalid(field, "The "+strings.ReplaceAll(field, "_", " ")+" must match the shop's domain.")
		}
	}
	currency := form.Get("currency_in")
	if currency == "" {
		currency = "RUB"
	}
	b := c.create(form.Get("order_id"), form.Get("amount"), currency)
	return ok(object{"success": "true", "link_url": "https://cardlink.link/link/" + b.ID,
		"link_page_url": "https://cardlink.link/transfer/" + b.ID, "bill_id": b.ID})
}

func (c *cardlink) takes(returnURL string) bool {
	domain := c.shop.Credentials["shop_domain"]
	u, err := url.Parse(returnURL)
	return err == nil && (domain == "" || strings.EqualFold(u.Hostname(), domain))
}

func (c *cardlink) status(r *http.Request, _ []byte) answer {
	b := c.bills.byID[r.URL.Query().Get("id")]
	if b == nil {
		return cardlinkRefusal("bill_not_found")
	}
	return ok(object{"id": b.ID, "order_id": b.Order, "status": b.Status, "active": !b.Closed, "type": "NORMAL", "amount": jsonNumber(b.Amount),
		"currency_in": b.Currency, "created_at": b.Changed.UTC().Format(time.DateTime), "success": true})
}

// cardlinkNotice is a form signed over some of its values; a refund has a form and a signature of
// its own.
func cardlinkNotice(shop account, b bill) (notice, bool) {
	token := shop.Credentials["api_token"]
	var form url.Values
	switch {
	case b.Refunded != "":
		payment, refund := "P"+b.ID, "R"+b.ID
		form = url.Values{"Id": {refund}, "Amount": {b.Refunded}, "Currency": {b.Currency}, "Status": {"SUCCESS"}, "InvId": {b.Order},
			"BillId": {b.ID}, "PaymentId": {payment}, "SignatureValue": {cardlinkSignature(token, b.Refunded, b.Currency, b.ID, payment, refund)}}
	case b.Status == "NEW" || b.Status == "PROCESS":
		return notice{}, false
	default:
		form = url.Values{"Status": {b.Status}, "InvId": {b.Order}, "Commission": {"2.54"}, "CurrencyIn": {b.Currency}, "OutSum": {b.Amount},
			"TrsId": {b.ID}, "AccountType": {"BANK_CARD"}, "SignatureValue": {cardlinkSignature(token, b.Amount, b.Order)}}
	}
	return notice{header: http.Header{"Content-Type": {"application/x-www-form-urlencoded"}}, body: []byte(form.Encode())}, true
}

func cardlinkSignature(token string, values ...string) string {
	return strings.ToUpper(cardlinkMAC(token, []byte(strings.Join(values, ":"))))
}

// cardlinkMAC is md5("<data>:<token>").
func cardlinkMAC(token string, data []byte) string {
	h := md5.New() //nolint:gosec // see the import
	h.Write(data)
	h.Write([]byte(":" + token))
	return hex.EncodeToString(h.Sum(nil))
}
