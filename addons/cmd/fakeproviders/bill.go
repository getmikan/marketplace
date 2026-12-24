package main

import (
	"net/http"
	"regexp"
	"time"
)

// bill is an invoice at a provider, in whatever words the provider has for it. At Tribute, which has
// no invoices, it is a purchase.
type bill struct {
	ID       string `json:"id"`
	Order    string `json:"order,omitempty"`
	Status   string `json:"status"`
	Amount   string `json:"amount"`
	Currency string `json:"currency"`
	// Closed: no payment of it is taken any more.
	Closed bool `json:"closed"`
	// Refunded is how much of it went back.
	Refunded string `json:"refunded,omitempty"`
	Product  int64  `json:"product_id,omitempty"`
	Buyer    int64  `json:"telegram_user_id,omitempty"`
	// Changed is the time in a notification, so that one sent again is the same to the byte.
	Changed time.Time `json:"changed"`
}

// words are the statuses of a bill in a provider's words, "" for what does not happen there. A
// refund that leaves the status alone has the word of a paid bill. After a payment that failed the
// bill takes another one.
type words struct{ open, paid, canceled, refunded, failed string }

// payment is how a bill is paid; what is empty is as the bill has it.
type payment struct {
	Amount   string `json:"amount"`
	Currency string `json:"currency"`
	Status   string `json:"status"`
}

// amountRe is a sum as the providers write it. Some give more decimals than a currency has.
var amountRe = regexp.MustCompile(`^[0-9]{1,12}(\.[0-9]{1,18})?$`)

func (b *bill) pay(w words, by payment, now time.Time) error {
	switch {
	case b.Closed || b.Status == w.paid:
		return refuse(http.StatusConflict, "the bill is closed")
	case by.Amount != "" && !amountRe.MatchString(by.Amount):
		return refuse(http.StatusBadRequest, `amount is a decimal string: "199.00"`)
	}
	b.Status, b.Changed = w.paid, now
	if by.Amount != "" {
		b.Amount = by.Amount
	}
	if by.Currency != "" {
		b.Currency = by.Currency
	}
	if by.Status != "" {
		b.Status = by.Status
	}
	b.Closed = b.Status != w.failed && (b.Status == w.paid || b.Status == w.canceled || b.Status == w.refunded)
	return nil
}

func (b *bill) cancel(w words, now time.Time) error {
	if b.Closed || w.canceled == "" {
		return refuse(http.StatusConflict, "the bill is closed")
	}
	b.Status, b.Closed, b.Changed = w.canceled, true, now
	return nil
}

func (b *bill) refund(w words, now time.Time) error {
	switch {
	case w.refunded == "":
		return refuse(http.StatusConflict, "the provider has no refunds")
	case b.Status != w.paid || b.Refunded == b.Amount:
		return refuse(http.StatusConflict, "there is nothing to refund")
	}
	b.Status, b.Refunded, b.Changed = w.refunded, b.Amount, now
	return nil
}
