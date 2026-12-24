package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/getmikan/marketplace/addons/internal/provider"
)

const (
	api = "https://rollypay.io/api/v1"
	// descriptionMax is RollyPay's own limit, in characters.
	descriptionMax = 255
)

// rollyPay is the RollyPay API (https://docs.rollypay.io). The order_id is the key of a payment: one
// order, one payment.
type rollyPay struct{}

type payment struct {
	ID       string      `json:"payment_id"`
	OrderID  string      `json:"order_id"`
	Status   string      `json:"status"`
	PayURL   string      `json:"pay_url"`
	Amount   json.Number `json:"amount"` // "1500.00"
	Currency string      `json:"payment_currency"`
}

// paymentIDs are the ids that fit into the path of a request.
var paymentIDs = regexp.MustCompile(`^[A-Za-z0-9_-]{1,80}$`)

// call sends one request and reads a 2xx answer into result. Any other is an error, and its status is
// returned beside it.
func (rollyPay) call(ctx context.Context, c *provider.Call, method, path string, body, result any) (status int, err error) {
	r := provider.Request{Method: method, URL: api + path, Secrets: []string{"api_key"}, Header: map[string]string{"X-Nonce": nonce()}}
	if body != nil {
		if r.Body, err = json.Marshal(body); err != nil {
			return 0, err
		}
		r.Header["Content-Type"] = "application/json"
	}
	if c.Settings.Bool("test") {
		r.Header["X-Test-Mode"] = "true"
	}
	resp, err := c.Fetch(ctx, r)
	if err != nil {
		return 0, err
	}
	if resp.Status/100 != http.StatusOK/100 {
		return resp.Status, refused(resp.Status)
	}
	if json.Unmarshal(resp.Body, result) != nil {
		return resp.Status, provider.ProviderUnavailable("RollyPay gave an unexpected answer")
	}
	return resp.Status, nil
}

// nonce is of one request: RollyPay takes none twice.
func nonce() string {
	raw := make([]byte, 16)
	rand.Read(raw)
	return hex.EncodeToString(raw)
}

// refused maps the HTTP statuses of RollyPay to the codes of the panel. The text of its error is left
// out: it may repeat what was sent.
func refused(status int) error {
	switch {
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		return provider.BadCredentials("RollyPay refused the API key").At("api_key", nil)
	case status == http.StatusNotFound:
		return provider.NotFound("RollyPay has no such payment")
	case status == http.StatusTooManyRequests || status >= http.StatusInternalServerError:
		return provider.ProviderUnavailable(fmt.Sprintf("RollyPay answered HTTP %d", status))
	}
	return provider.Refused("rollypay_http_"+strconv.Itoa(status), fmt.Sprintf("RollyPay refused the request (HTTP %d)", status))
}

// Check reads the terminal of the API key. The balance would need its id, though the documentation says
// the key is enough.
func (p rollyPay) Check(ctx context.Context, c *provider.Call) error {
	type terminal struct {
		ID string `json:"id"`
	}
	var terminals []terminal
	if _, err := p.call(ctx, c, http.MethodGet, "/terminals", nil, &terminals); err != nil {
		return err
	}
	if !slices.ContainsFunc(terminals, func(t terminal) bool { return t.ID != "" }) {
		return provider.ProviderUnavailable("RollyPay gave no terminal")
	}
	return nil
}

// CreateInvoice opens a payment whose order_id is the idempotency key. On a 409 the order has one from
// an earlier attempt, and that is the invoice.
func (p rollyPay) CreateInvoice(ctx context.Context, c *provider.Call, r provider.InvoiceRequest) (provider.Invoice, error) {
	var made payment
	status, err := p.call(ctx, c, http.MethodPost, "/payments", newPayment(c.Settings, r), &made)
	switch {
	case status == http.StatusConflict:
		return p.existing(ctx, c, r)
	case err != nil:
		return provider.Invoice{}, err
	}
	return made.opened()
}

// newPayment is the body of POST /payments.
func newPayment(s provider.Settings, r provider.InvoiceRequest) map[string]any {
	body := map[string]any{
		"amount":           provider.FormatMinor(r.Amount.Minor),
		"payment_currency": r.Amount.Currency,
		"order_id":         r.IdempotencyKey,
	}
	if description := strings.TrimSpace(r.Description); description != "" {
		body["description"] = provider.Truncate(description, descriptionMax)
	}
	if r.ReturnURL != "" {
		body["success_redirect_url"], body["fail_redirect_url"] = r.ReturnURL, r.ReturnURL
	}
	if method := s.String("method"); method != "" {
		body["payment_method"] = method
	}
	if s.Bool("test") {
		body["test"] = true
	}
	return body
}

// opened is the payment as the panel's invoice.
func (p payment) opened() (provider.Invoice, error) {
	link, err := url.Parse(p.PayURL)
	if err != nil || link.Scheme != "https" || link.Host == "" || !paymentIDs.MatchString(p.ID) {
		return provider.Invoice{}, provider.ProviderUnavailable("RollyPay gave no payment link")
	}
	return provider.Invoice{ExternalID: p.ID, PayURL: p.PayURL}, nil
}

// existing is the payment an earlier attempt at r made. The panel hands out no link of an invoice it
// asks for again, so a payment under way or paid is somebody else's, as is one of another sum: a panel set
// up anew counts its orders from one again, and those of the old one are RollyPay's for good.
func (p rollyPay) existing(ctx context.Context, c *provider.Call, r provider.InvoiceRequest) (provider.Invoice, error) {
	var list json.RawMessage
	query := url.Values{"order_id": {r.IdempotencyKey}, "limit": {"5"}}
	if _, err := p.call(ctx, c, http.MethodGet, "/payments?"+query.Encode(), nil, &list); err != nil {
		return provider.Invoice{}, err
	}
	for _, found := range paymentsIn(list) {
		if found.OrderID == r.IdempotencyKey && found.Status == "created" && found.isFor(r.Amount) {
			return found.opened()
		}
	}
	return provider.Invoice{}, provider.Refused("rollypay_order_exists", "RollyPay already has a payment for this order, and it is not the invoice asked for")
}

func (p payment) isFor(sum provider.Money) bool {
	minor, ok := minorOf(p.Amount)
	return ok && minor == sum.Minor && p.Currency == sum.Currency
}

// paymentsIn reads a list of payments: an array, or an object with one among its fields. The
// documentation has the latter, {"items": […], "total": …}.
func paymentsIn(list json.RawMessage) []payment {
	var bare []payment
	if json.Unmarshal(list, &bare) == nil {
		return bare
	}
	var object map[string]json.RawMessage
	if json.Unmarshal(list, &object) != nil {
		return nil
	}
	var all []payment
	for _, field := range object {
		var some []payment
		if json.Unmarshal(field, &some) == nil {
			all = append(all, some...)
		}
	}
	return all
}

// Status gives the amount and the currency of the order as RollyPay has them, for the panel to compare.
func (p rollyPay) Status(ctx context.Context, c *provider.Call, externalID string) (provider.Status, error) {
	if !paymentIDs.MatchString(externalID) {
		return provider.Status{}, provider.BadRequest("external_id is not a RollyPay payment id")
	}
	var found payment
	if _, err := p.call(ctx, c, http.MethodGet, "/payments/"+externalID, nil, &found); err != nil {
		return provider.Status{}, err
	}
	minor, ok := minorOf(found.Amount)
	if !ok || found.Currency == "" {
		return provider.Status{}, provider.ProviderUnavailable("RollyPay gave a payment without an amount")
	}
	status := provider.StatusPending
	switch found.Status {
	case "paid":
		status = provider.StatusPaid
	case "expired", "canceled", "chargeback", "refunded":
		status = provider.StatusCanceled
	}
	return provider.Status{Status: status, Amount: provider.Money{Minor: minor, Currency: found.Currency}}, nil
}

// minorOf reads an amount RollyPay may write with eight digits after the point. Only zeros may stand
// past the second: a fraction of a kopeck never counts as paid in full.
func minorOf(amount json.Number) (int64, bool) {
	whole, fraction, _ := strings.Cut(amount.String(), ".")
	if fraction = strings.TrimRight(fraction, "0"); fraction != "" {
		whole += "." + fraction
	}
	return provider.ParseMinor(whole)
}

// Webhook takes an event signed by the signing secret and names the payment of payment.paid. After
// other events nothing is to be asked.
func (rollyPay) Webhook(ctx context.Context, c *provider.Call, n provider.Notification) (string, error) {
	timestamp := n.Header.Get("X-Timestamp")
	if timestamp == "" {
		return "", provider.BadRequest("the notification has no time")
	}
	signed := append([]byte(timestamp+"."), n.Body...)
	genuine, err := c.Verify(ctx, "signing_secret", provider.HMACSHA256, n.Header.Get("X-Signature"), signed)
	if err != nil {
		return "", err
	}
	if !genuine {
		return "", provider.BadRequest("the signature does not match the signing secret")
	}
	var event struct {
		Type      string `json:"event_type"`
		PaymentID string `json:"payment_id"`
	}
	if json.Unmarshal(n.Body, &event) != nil || event.Type == "" {
		return "", provider.BadRequest("not a RollyPay event")
	}
	if event.Type != "payment.paid" {
		return "", nil
	}
	if !paymentIDs.MatchString(event.PaymentID) {
		return "", provider.BadRequest("a paid event without a payment")
	}
	return event.PaymentID, nil
}
