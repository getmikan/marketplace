package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"

	"github.com/getmikan/marketplace/addons/internal/provider"
)

// platega is the Platega API: every request carries X-MerchantId, which the adapter puts in, and
// X-Secret, which the panel does. Without a payment method the payer picks one on Platega's page (POST
// /v2/transaction/process); with one, the invoice is made for that method (POST /transaction/process).
type platega struct{}

const (
	api = "https://app.platega.io"
	// keySecret is the name of the secret key in the manifest.
	keySecret = "secret"

	merchantHeader = "X-MerchantId"
	keyHeader      = "X-Secret"

	statusConfirmed = "CONFIRMED"
	// descriptionMax is how many characters of a description Platega takes.
	descriptionMax = 255
	// noDescription stands for an empty one, which Platega does not take.
	noDescription = "VPN"
)

var uuidRe = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// refusedKeys is what the admin reads at the key: Platega does not say which of the two it refused.
var refusedKeys = manifest.Text{"ru": "Platega не приняла ID мерчанта или секретный ключ", "en": "Platega refused the merchant ID or the secret key"}

// call sends one request with the credentials and reads the answer into answer; body is nil for a GET.
func call(ctx context.Context, c *provider.Call, method, path string, body, answer any) error {
	r := provider.Request{Method: method, URL: api + path, Header: map[string]string{merchantHeader: c.Settings.String("merchant_id")}, Secrets: []string{keySecret}}
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return err
		}
		r.Header["Content-Type"], r.Body = "application/json", raw
	}
	resp, err := c.Fetch(ctx, r)
	if err != nil {
		return err
	}
	if err := refusalOf(resp.Status); err != nil {
		return err
	}
	if json.Unmarshal(resp.Body, answer) != nil {
		return provider.ProviderUnavailable("Platega gave an unexpected answer")
	}
	return nil
}

// refusalOf is the error of an answer with the HTTP status, nil for a good one.
func refusalOf(status int) error {
	switch {
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		return provider.BadCredentials(refusedKeys["en"]).At(keySecret, refusedKeys)
	case status == http.StatusNotFound:
		return provider.NotFound("Platega has no such transaction")
	case status == http.StatusTooManyRequests || status >= http.StatusInternalServerError:
		return provider.ProviderUnavailable(fmt.Sprintf("Platega answered HTTP %d", status))
	case status/100 != 2:
		return provider.Refused("platega_http_"+strconv.Itoa(status), fmt.Sprintf("Platega refused the request (HTTP %d)", status))
	}
	return nil
}

// zeroID is a valid transaction id nobody owns: Platega has no "who am I" call, so Check asks for it. 404
// means the credentials were accepted, 401 that they were not.
const zeroID = "00000000-0000-0000-0000-000000000000"

func (platega) Check(ctx context.Context, c *provider.Call) error {
	err := call(ctx, c, http.MethodGet, "/transaction/"+zeroID, nil, &struct{}{})
	var refused *provider.Error
	if errors.As(err, &refused) && refused.Code == provider.CodeNotFound {
		return nil
	}
	return err
}

// CreateInvoice makes the payment link. Platega has no idempotency keys and no lookup by our order, so a
// retried request can open a second link; only the one the panel stored is ever checked, and an unpaid
// extra expires on its own.
func (platega) CreateInvoice(ctx context.Context, c *provider.Call, r provider.InvoiceRequest) (provider.Invoice, error) {
	if r.ReturnURL == "" {
		return provider.Invoice{}, provider.BadRequest("Platega needs return_url")
	}
	path, body, err := transactionOf(c.Settings, r)
	if err != nil {
		return provider.Invoice{}, err
	}
	var res struct {
		ID       string `json:"transactionId"`
		URL      string `json:"url"`
		Redirect string `json:"redirect"`
	}
	if err := call(ctx, c, http.MethodPost, path, body, &res); err != nil {
		return provider.Invoice{}, err
	}
	link := res.URL
	if link == "" {
		link = res.Redirect
	}
	if !uuidRe.MatchString(res.ID) || !httpsURL(link) {
		return provider.Invoice{}, provider.ProviderUnavailable("Platega gave no payment link")
	}
	return provider.Invoice{ExternalID: res.ID, PayURL: link}, nil
}

// transactionOf is the request for a payment link and where it goes.
func transactionOf(s provider.Settings, r provider.InvoiceRequest) (path string, body map[string]any, err error) {
	description := provider.Truncate(strings.TrimSpace(r.Description), descriptionMax)
	if description == "" {
		description = noDescription
	}
	body = map[string]any{
		"paymentDetails": map[string]any{"amount": json.Number(provider.FormatMinor(r.Amount.Minor)), "currency": r.Amount.Currency},
		"description":    description,
		"return":         r.ReturnURL,
		"failedUrl":      r.ReturnURL,
		"orderId":        r.IdempotencyKey,
		"payload":        r.IdempotencyKey,
	}
	method := s.String("method")
	if method == "" {
		return "/v2/transaction/process", body, nil
	}
	number, err := strconv.Atoi(method)
	if err != nil {
		return "", nil, provider.BadRequest("the setting method is not a number")
	}
	body["paymentMethod"] = number
	return "/transaction/process", body, nil
}

func httpsURL(s string) bool {
	u, err := url.Parse(s)
	return err == nil && u.Scheme == "https" && u.Host != ""
}

// Status: CONFIRMED → paid, CANCELED and CHARGEBACKED → canceled, the rest pending. The amount and
// currency are Platega's, for the panel to compare.
func (platega) Status(ctx context.Context, c *provider.Call, externalID string) (provider.Status, error) {
	if !uuidRe.MatchString(externalID) {
		return provider.Status{}, provider.BadRequest("external_id is not a Platega transaction id")
	}
	var res struct {
		Status  string `json:"status"`
		Details struct {
			Amount   json.Number `json:"amount"`
			Currency string      `json:"currency"`
		} `json:"paymentDetails"`
	}
	if err := call(ctx, c, http.MethodGet, "/transaction/"+externalID, nil, &res); err != nil {
		return provider.Status{}, err
	}
	amount, ok := parseAmount(res.Details.Amount.String())
	if !ok || res.Details.Currency == "" {
		return provider.Status{}, provider.ProviderUnavailable("Platega gave a transaction without an amount")
	}
	status := provider.StatusPending
	switch res.Status {
	case statusConfirmed:
		status = provider.StatusPaid
	case "CANCELED", "CHARGEBACKED":
		status = provider.StatusCanceled
	}
	return provider.Status{Status: status, Amount: provider.Money{Minor: amount, Currency: res.Details.Currency}}, nil
}

// parseAmount reads Platega's amount, which comes with sixteen decimals (10.5000000000000000) and has the
// buyer's fee in it: 5% on 169.15 is 177.6075. What is past the kopecks is dropped and never rounded up:
// an amount short of the price by a part of a kopeck does not cover it.
func parseAmount(s string) (int64, bool) {
	if whole, frac, ok := strings.Cut(s, "."); ok && len(frac) > 2 && strings.Trim(frac, "0123456789") == "" {
		s = whole + "." + frac[:2]
	}
	return provider.ParseMinor(s)
}

// Webhook wants the merchant of the settings in X-MerchantId and the key in X-Secret, which Platega puts
// on every callback, then names the transaction of a CONFIRMED one; other statuses are ignored. The panel
// compares the key: here is only the name of the secret a header came with, and an X-Secret that is among
// the headers all the same is not the key.
func (platega) Webhook(_ context.Context, c *provider.Call, n provider.Notification) (string, error) {
	merchant := c.Settings.String("merchant_id")
	if merchant == "" || n.Header.Get(merchantHeader) != merchant || n.SecretHeader(keyHeader) != keySecret {
		return "", provider.BadRequest("the callback credentials do not match")
	}
	var callback struct {
		ID     string `json:"id"`
		Status string `json:"status"`
	}
	if json.Unmarshal(n.Body, &callback) != nil || callback.Status == "" {
		return "", provider.BadRequest("not a Platega callback")
	}
	if callback.Status != statusConfirmed {
		return "", nil
	}
	if !uuidRe.MatchString(callback.ID) {
		return "", provider.BadRequest("a confirmed callback without a transaction")
	}
	return callback.ID, nil
}
