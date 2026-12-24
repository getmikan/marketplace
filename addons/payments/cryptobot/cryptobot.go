package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/getmikan/marketplace/addons/internal/provider"
)

const (
	mainAPI = "https://pay.crypt.bot/api"
	testAPI = "https://testnet-pay.crypt.bot/api"

	// invoiceTTL is how long an invoice can be paid.
	invoiceTTL = time.Hour
	// activeLooked is how many of the latest active invoices are searched for one opened before.
	activeLooked = 100
	// descriptionMax is Crypto Pay's own limit, in characters.
	descriptionMax = 1024
)

// cryptoBot is the Crypto Pay API of @CryptoBot. Invoices are in fiat; the payer picks the coin.
type cryptoBot struct{}

type invoice struct {
	ID     int64  `json:"invoice_id"`
	Status string `json:"status"` // active | paid | expired
	Fiat   string `json:"fiat"`
	// Amount is a string in the documentation and a number in some answers. It is read only when it is
	// asked for: an odd one must not hide the other invoices of a list.
	Amount  json.RawMessage `json:"amount"`
	Payload string          `json:"payload"`
	BotURL  string          `json:"bot_invoice_url"`
	WebURL  string          `json:"web_app_invoice_url"`
}

type invoices struct {
	Items []invoice `json:"items"`
}

// opened is the invoice for the panel; ok is false when it has no id or no link. A browser gets the
// link to the bot too where Crypto Pay gave none to a page.
func (i invoice) opened(browser bool) (_ provider.Invoice, ok bool) {
	link := i.BotURL
	if browser && i.WebURL != "" {
		link = i.WebURL
	}
	return provider.Invoice{ExternalID: strconv.FormatInt(i.ID, 10), PayURL: link}, i.ID > 0 && link != ""
}

// call asks a method of the API on the network of the settings.
func (cryptoBot) call(ctx context.Context, c *provider.Call, method string, body, result any) error {
	raw, err := json.Marshal(body)
	if err != nil {
		return err
	}
	api := mainAPI
	if c.Settings.Bool("testnet") {
		api = testAPI
	}
	resp, err := c.Fetch(ctx, provider.Request{Method: http.MethodPost, URL: api + "/" + method, Body: raw,
		Header: map[string]string{"Content-Type": "application/json"}, Secrets: []string{"token"}})
	if err != nil {
		return err
	}
	var answer struct {
		OK     bool            `json:"ok"`
		Result json.RawMessage `json:"result"`
		Error  struct {
			Name string `json:"name"`
		} `json:"error"`
	}
	if json.Unmarshal(resp.Body, &answer) != nil {
		return provider.ProviderUnavailable(fmt.Sprintf("CryptoBot answered HTTP %d with something that is not its JSON", resp.Status))
	}
	if !answer.OK {
		return refused(resp.Status, answer.Error.Name)
	}
	if json.Unmarshal(answer.Result, result) != nil {
		return provider.ProviderUnavailable("CryptoBot gave an unexpected result")
	}
	return nil
}

// errorNames are the names of errors that fit into a code of the panel.
var errorNames = regexp.MustCompile(`^[A-Za-z0-9_]{1,40}$`)

// refused maps an error of Crypto Pay, {"ok":false,"error":{"code":401,"name":"UNAUTHORIZED"}}, to the
// codes of the panel.
func refused(status int, name string) error {
	switch {
	case status == http.StatusUnauthorized || name == "UNAUTHORIZED":
		return provider.BadCredentials("CryptoBot refused the API token").At("token", nil)
	case status == http.StatusTooManyRequests || status >= http.StatusInternalServerError:
		return provider.ProviderUnavailable(fmt.Sprintf("CryptoBot answered HTTP %d", status))
	}
	if !errorNames.MatchString(name) {
		name = "error"
	}
	return provider.Refused("cryptobot_"+strings.ToLower(name), fmt.Sprintf("CryptoBot refused the request (HTTP %d, %s)", status, name))
}

// Check asks for the app the token belongs to.
func (b cryptoBot) Check(ctx context.Context, c *provider.Call) error {
	var app struct{}
	return b.call(ctx, c, "getMe", struct{}{}, &app)
}

// CreateInvoice opens an invoice in fiat. Crypto Pay has no idempotency keys: the key goes into the
// payload, and an active invoice with it is the one an earlier attempt opened. One of another sum is of a
// panel that counted its orders before this one: the buyer would pay what that one asked for.
func (b cryptoBot) CreateInvoice(ctx context.Context, c *provider.Call, r provider.InvoiceRequest) (provider.Invoice, error) {
	var active invoices
	if err := b.call(ctx, c, "getInvoices", map[string]any{"status": "active", "count": activeLooked}, &active); err != nil {
		return provider.Invoice{}, err
	}
	for _, inv := range active.Items {
		if found, ok := inv.opened(r.BrowserCheckout); ok && inv.Payload == r.IdempotencyKey && inv.isFor(r.Amount) {
			return found, nil
		}
	}
	var inv invoice
	if err := b.call(ctx, c, "createInvoice", newInvoice(r), &inv); err != nil {
		return provider.Invoice{}, err
	}
	made, ok := inv.opened(r.BrowserCheckout)
	if !ok {
		return provider.Invoice{}, provider.ProviderUnavailable("CryptoBot gave no invoice link")
	}
	return made, nil
}

// newInvoice is the body of createInvoice.
func newInvoice(r provider.InvoiceRequest) map[string]any {
	body := map[string]any{
		"currency_type": "fiat",
		"fiat":          r.Amount.Currency,
		"amount":        provider.FormatMinor(r.Amount.Minor),
		"payload":       r.IdempotencyKey,
		"expires_in":    int(invoiceTTL.Seconds()),
	}
	if r.Description != "" {
		body["description"] = provider.Truncate(r.Description, descriptionMax)
	}
	if r.ReturnURL != "" {
		body["paid_btn_name"], body["paid_btn_url"] = "callback", r.ReturnURL
	}
	return body
}

var invoiceIDs = regexp.MustCompile(`^[0-9]{1,18}$`)

// Status gives the amount and the currency as CryptoBot has them, for the panel to compare.
func (b cryptoBot) Status(ctx context.Context, c *provider.Call, externalID string) (provider.Status, error) {
	if !invoiceIDs.MatchString(externalID) {
		return provider.Status{}, provider.BadRequest("external_id is not a CryptoBot invoice id")
	}
	var found invoices
	if err := b.call(ctx, c, "getInvoices", map[string]any{"invoice_ids": externalID}, &found); err != nil {
		return provider.Status{}, err
	}
	for _, inv := range found.Items {
		if strconv.FormatInt(inv.ID, 10) == externalID {
			return inv.state()
		}
	}
	return provider.Status{}, provider.NotFound("CryptoBot has no such invoice")
}

// price is the sum of an invoice in fiat.
func (i invoice) price() (_ provider.Money, ok bool) {
	minor, ok := provider.ParseMinor(strings.Trim(string(i.Amount), `"`))
	return provider.Money{Minor: minor, Currency: i.Fiat}, ok && i.Fiat != ""
}

func (i invoice) isFor(sum provider.Money) bool {
	price, ok := i.price()
	return ok && price == sum
}

func (i invoice) state() (provider.Status, error) {
	price, ok := i.price()
	if !ok {
		return provider.Status{}, provider.ProviderUnavailable("CryptoBot gave an invoice without a fiat amount")
	}
	status := provider.StatusPending
	switch i.Status {
	case "paid":
		status = provider.StatusPaid
	case "expired":
		status = provider.StatusCanceled
	}
	return provider.Status{Status: status, Amount: price}, nil
}

// Webhook takes an update signed by the token and names the invoice of invoice_paid. Other updates are
// about nothing the panel waits for.
func (cryptoBot) Webhook(ctx context.Context, c *provider.Call, n provider.Notification) (string, error) {
	genuine, err := c.Verify(ctx, "token", provider.HMACSHA256KeySHA256, n.Header.Get("Crypto-Pay-Api-Signature"), n.Body)
	if err != nil {
		return "", err
	}
	if !genuine {
		return "", provider.BadRequest("the signature does not match the API token")
	}
	var update struct {
		Type    string `json:"update_type"`
		Payload struct {
			ID int64 `json:"invoice_id"`
		} `json:"payload"`
	}
	if json.Unmarshal(n.Body, &update) != nil || update.Type == "" {
		return "", provider.BadRequest("not a CryptoBot update")
	}
	if update.Type != "invoice_paid" {
		return "", nil
	}
	if update.Payload.ID <= 0 {
		return "", provider.BadRequest("an invoice_paid update without an invoice")
	}
	return strconv.FormatInt(update.Payload.ID, 10), nil
}
