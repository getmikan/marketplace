package provider

import (
	"context"
	"net/http"
	"net/mail"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"
	"github.com/Miroshka000/mikan/sdk/addon-go/settings"
)

var (
	// externalIDs are the ids the panel takes for an invoice.
	externalIDs = regexp.MustCompile(`^[!-~]{1,256}$`)
	// idempotencyKeys are those every provider takes.
	idempotencyKeys = regexp.MustCompile(`^[!-~]{1,64}$`)
)

type checkResult struct {
	OK       bool               `json:"ok"`
	Problems []settings.Problem `json:"problems,omitempty"`
}

// check answers a refusal of the provider as a problem of the form, where the admin sees it: an error of
// the item would show him its code alone.
func (s *service) check(ctx context.Context, c *Call, _ []byte) (any, error) {
	err := s.provider.Check(ctx, c)
	if err == nil {
		return checkResult{OK: true}, nil
	}
	refused := failureOf(err)
	if refused.Retry || refused.Code == CodeMisconfigured {
		return nil, refused
	}
	c.Log.Warn("the settings are refused", "field", refused.Field, "reason", refused)
	return checkResult{Problems: []settings.Problem{problemOf(refused)}}, nil
}

// problemMessageMax is how many characters of a message the panel takes.
const problemMessageMax = 500

// credentialsText is what the admin reads of the refusal every provider has.
var credentialsText = manifest.Text{"ru": "Провайдер не принял ключи", "en": "The provider refused the keys"}

func problemOf(refused *Error) settings.Problem {
	text := refused.Text
	switch {
	case text != nil:
	case refused.Code == CodeBadCredentials:
		text = credentialsText
	default:
		text = manifest.Text{"en": strings.TrimPrefix(refused.Error(), refused.Code+": ")}
	}
	message := map[string]string{}
	for lang, line := range text {
		message[lang] = Truncate(line, problemMessageMax)
	}
	return settings.Problem{Field: refused.Field, Code: refused.Code, Message: message}
}

type invoiceBody struct {
	PaymentID       int64     `json:"payment_id"`
	IdempotencyKey  string    `json:"idempotency_key"`
	Amount          wireMoney `json:"amount"`
	Description     string    `json:"description"`
	ReturnURL       string    `json:"return_url"`
	WebhookURL      string    `json:"webhook_url"`
	ReceiptEmail    string    `json:"receipt_email"`
	BrowserCheckout bool      `json:"browser_checkout"`
	TgID            int64     `json:"tg_id"`
}

type invoiceResult struct {
	ExternalID string `json:"external_id"`
	PayURL     string `json:"pay_url"`
}

func (s *service) invoice(ctx context.Context, c *Call, body []byte) (any, error) {
	var in invoiceBody
	if err := decode(body, &in); err != nil {
		return nil, err
	}
	r, err := s.requestOf(in)
	if err != nil {
		return nil, err
	}
	made, err := s.provider.CreateInvoice(ctx, c, r)
	if err != nil {
		return nil, err
	}
	if !externalIDs.MatchString(made.ExternalID) || made.PayURL == "" {
		return nil, ProviderUnavailable("the provider gave no invoice")
	}
	c.externalID = made.ExternalID
	return invoiceResult(made), nil
}

// requestOf is the invoice the panel asks for, held to what the adapter's manifest lets it ask.
func (s *service) requestOf(in invoiceBody) (InvoiceRequest, error) {
	amount, err := in.Amount.money()
	switch {
	case err != nil:
		return InvoiceRequest{}, BadRequest(err.Error())
	case in.PaymentID <= 0:
		return InvoiceRequest{}, BadRequest("payment_id is not positive")
	case !idempotencyKeys.MatchString(in.IdempotencyKey):
		return InvoiceRequest{}, BadRequest("idempotency_key is not 1-64 visible characters of ASCII")
	case !slices.Contains(s.payment.Currencies, amount.Currency):
		return InvoiceRequest{}, BadRequest("the manifest does not have the currency " + strconv.Quote(amount.Currency))
	case !isWebURL(in.ReturnURL):
		return InvoiceRequest{}, BadRequest("return_url is no http(s) URL")
	case !isWebURL(in.WebhookURL):
		return InvoiceRequest{}, BadRequest("webhook_url is no http(s) URL")
	case in.ReceiptEmail != "" && !(s.can(capReceiptEmail) && isEmail(in.ReceiptEmail)):
		return InvoiceRequest{}, BadRequest("receipt_email is unsupported or invalid")
	case s.can(capTelegramBuyer) != (in.TgID > 0) || in.TgID < 0:
		// The buyer's account goes to the adapter whose provider ties a payment to it, which has no
		// invoice without one, and to no other.
		return InvoiceRequest{}, BadRequest("tg_id is there without the capability telegram_buyer, or is missing with it")
	}
	return InvoiceRequest{PaymentID: in.PaymentID, IdempotencyKey: in.IdempotencyKey, Amount: amount, Description: in.Description,
		ReturnURL: in.ReturnURL, WebhookURL: in.WebhookURL, ReceiptEmail: in.ReceiptEmail, BrowserCheckout: in.BrowserCheckout, TgID: in.TgID}, nil
}

// isWebURL takes "" too: some providers need no address to come back to.
func isWebURL(s string) bool {
	if s == "" {
		return true
	}
	u, err := url.Parse(s)
	return err == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Host != ""
}

func isEmail(s string) bool {
	const longest = 254
	address, err := mail.ParseAddress(s)
	return err == nil && address.Address == s && len(s) <= longest
}

type statusResult struct {
	Status string    `json:"status"`
	Amount wireMoney `json:"amount"`
}

func (s *service) status(ctx context.Context, c *Call, body []byte) (any, error) {
	if err := c.about(body); err != nil {
		return nil, err
	}
	got, err := s.provider.Status(ctx, c, c.externalID)
	switch {
	case err != nil:
		return nil, err
	case !slices.Contains([]string{StatusPending, StatusPaid, StatusCanceled, StatusRefunded}, got.Status):
		return nil, ProviderUnavailable("the provider gave an unknown status")
	case got.Amount.Minor < 0 || got.Amount.Currency == "":
		return nil, ProviderUnavailable("the provider gave no amount of the invoice")
	}
	return statusResult{got.Status, got.Amount.wire()}, nil
}

// about reads which invoice an item is about.
func (c *Call) about(body []byte) error {
	var in struct {
		ExternalID string `json:"external_id"`
	}
	if err := decode(body, &in); err != nil {
		return err
	}
	if !externalIDs.MatchString(in.ExternalID) {
		return BadRequest("external_id is not 1-256 visible characters of ASCII")
	}
	c.externalID = in.ExternalID
	return nil
}

type webhookBody struct {
	RemoteIP      string              `json:"remote_ip"`
	Headers       map[string][]string `json:"headers"`
	SecretHeaders map[string]string   `json:"secret_headers"`
	Body          []byte              `json:"body_base64"`
}

func (b webhookBody) notification() Notification {
	n := Notification{RemoteIP: b.RemoteIP, Header: http.Header{}, Body: b.Body, secrets: map[string]string{}}
	for name, values := range b.Headers {
		for _, value := range values {
			n.Header.Add(name, value)
		}
	}
	for name, secret := range b.SecretHeaders {
		n.secrets[http.CanonicalHeaderKey(name)] = secret
	}
	return n
}

type webhookResult struct {
	ExternalID string `json:"external_id,omitempty"` // left out for a notification about no invoice
}

func (s *service) webhook(ctx context.Context, c *Call, body []byte) (any, error) {
	var in webhookBody
	if err := decode(body, &in); err != nil {
		return nil, err
	}
	externalID, err := s.provider.Webhook(ctx, c, in.notification())
	switch {
	case err != nil:
		return nil, err
	case externalID != "" && !externalIDs.MatchString(externalID):
		return nil, BadRequest("the notification names an invoice no adapter gives")
	}
	c.externalID = externalID
	return webhookResult{externalID}, nil
}

func (s *service) refund(ctx context.Context, c *Call, body []byte) (any, error) {
	if s.refunder == nil {
		return nil, NotFound("this adapter does not refund")
	}
	if err := c.about(body); err != nil {
		return nil, err
	}
	var in struct {
		Amount wireMoney `json:"amount"`
	}
	if err := decode(body, &in); err != nil {
		return nil, err
	}
	amount, err := in.Amount.money()
	if err != nil {
		return nil, BadRequest(err.Error())
	}
	if err := s.refunder.Refund(ctx, c, c.externalID, amount); err != nil {
		return nil, err
	}
	return struct{}{}, nil
}
