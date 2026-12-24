package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"

	"github.com/getmikan/marketplace/addons/internal/provider"
)

const (
	// api is the same for the test shops: their keys make the difference.
	api = "https://api.yookassa.ru/v3"
	// secretKey is the secret of the manifest. The panel sends it with the shop ID as Basic.
	secretKey = "secret_key"
	// descriptionMax is how many characters YooKassa takes in a description, also in a receipt.
	descriptionMax = 128
)

// yooKassa is the YooKassa API v3.
type yooKassa struct{}

type sum struct {
	Value    string `json:"value"`
	Currency string `json:"currency"`
}

type payment struct {
	ID           string `json:"id"`
	Status       string `json:"status"` // pending | waiting_for_capture | succeeded | canceled
	Amount       sum    `json:"amount"`
	Confirmation struct {
		URL string `json:"confirmation_url"`
	} `json:"confirmation"`
}

// ask sends a request to the API and reads the answer into out.
func ask(ctx context.Context, c *provider.Call, method, path, idempotenceKey string, body, out any) error {
	r := provider.Request{Method: method, URL: api + path, Secrets: []string{secretKey},
		Header: map[string]string{"Content-Type": "application/json"}}
	if idempotenceKey != "" {
		r.Header["Idempotence-Key"] = idempotenceKey
	}
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return err
		}
		r.Body = raw
	}
	resp, err := c.Fetch(ctx, r)
	switch {
	case err != nil:
		return err
	case resp.Status/100 != http.StatusOK/100:
		return refusalOf(resp)
	case json.Unmarshal(resp.Body, out) != nil:
		return provider.ProviderUnavailable("YooKassa answered with something that is not JSON")
	}
	return nil
}

// What of an error may go into the journal: YooKassa's own words, and nothing of the buyer.
var (
	errorCodes = regexp.MustCompile(`^[a-z0-9_]{1,40}$`)
	parameters = regexp.MustCompile(`^[A-Za-z0-9_.\[\]]{1,40}$`)
)

// keysRefused names both, as YooKassa does not tell which of the two is wrong.
var keysRefused = manifest.Text{"ru": "ЮKassa не приняла shopId или секретный ключ", "en": "YooKassa refused the shop ID or the secret key"}

// refusalOf reads an error of the API.
func refusalOf(resp provider.Response) error {
	switch {
	case resp.Status == http.StatusUnauthorized:
		return provider.BadCredentials(keysRefused["en"]).At(secretKey, keysRefused)
	case resp.Status == http.StatusNotFound:
		return provider.NotFound("YooKassa does not have what it was asked for (HTTP 404)")
	case resp.Status == http.StatusTooManyRequests || resp.Status >= http.StatusInternalServerError:
		return provider.ProviderUnavailable(fmt.Sprintf("YooKassa answered HTTP %d", resp.Status))
	}
	var e struct {
		Code      string `json:"code"`
		Parameter string `json:"parameter"`
	}
	// A refusal is one whatever its body, and a body that is not JSON leaves the code empty.
	_ = json.Unmarshal(resp.Body, &e)
	if !errorCodes.MatchString(e.Code) {
		e.Code = "error"
	}
	reason := fmt.Sprintf("YooKassa refused the request (HTTP %d, %s)", resp.Status, e.Code)
	// "invalid_request" alone says little: the field tells what the shop wants, e.g. "receipt" when
	// it has 54-FZ receipts switched on.
	if parameters.MatchString(e.Parameter) {
		reason += ", parameter " + e.Parameter
	}
	return provider.Refused("yookassa_"+e.Code, reason)
}

// Check asks for the shop's own account with the keys.
func (yooKassa) Check(ctx context.Context, c *provider.Call) error {
	return ask(ctx, c, http.MethodGet, "/me", "", nil, &struct{}{})
}

// CreateInvoice opens a payment with a redirect to YooKassa's page. The idempotency key goes to
// YooKassa as Idempotence-Key: a retry returns the same payment.
func (yooKassa) CreateInvoice(ctx context.Context, c *provider.Call, r provider.InvoiceRequest) (provider.Invoice, error) {
	if r.ReturnURL == "" {
		return provider.Invoice{}, provider.BadRequest("YooKassa requires return_url")
	}
	body, err := orderOf(r, c.Settings.String("receipt_vat_code"))
	if err != nil {
		return provider.Invoice{}, err
	}
	var p payment
	if err := ask(ctx, c, http.MethodPost, "/payments", r.IdempotencyKey, body, &p); err != nil {
		return provider.Invoice{}, err
	}
	if !paymentIDs.MatchString(p.ID) || p.Confirmation.URL == "" {
		return provider.Invoice{}, provider.ProviderUnavailable("YooKassa gave no payment link")
	}
	return provider.Invoice{ExternalID: p.ID, PayURL: p.Confirmation.URL}, nil
}

// orderOf is the payment to open. Maps keep its fields in the order the adapter of protocol v1 sent
// them in: YooKassa may be asked again for a payment opened before the update, with the same key.
func orderOf(r provider.InvoiceRequest, vatCode string) (map[string]any, error) {
	amount := sum{Value: provider.FormatMinor(r.Amount.Minor), Currency: r.Amount.Currency}
	order := map[string]any{
		"amount":       amount,
		"capture":      true,
		"confirmation": map[string]string{"type": "redirect", "return_url": r.ReturnURL},
		"metadata":     map[string]string{"mikan_payment_id": strconv.FormatInt(r.PaymentID, 10)},
	}
	if r.Description != "" {
		order["description"] = provider.Truncate(r.Description, descriptionMax)
	}
	if vatCode == "" || r.ReceiptEmail == "" {
		return order, nil
	}
	code, err := strconv.Atoi(vatCode)
	if err != nil {
		return nil, provider.BadRequest("receipt_vat_code is not a number")
	}
	item := map[string]any{"description": "Subscription", "quantity": 1, "amount": amount, "vat_code": code,
		"payment_mode": "full_payment", "payment_subject": "service"}
	if r.Description != "" {
		item["description"] = order["description"]
	}
	order["receipt"] = map[string]any{"customer": map[string]string{"email": r.ReceiptEmail}, "items": []map[string]any{item}}
	return order, nil
}

// paymentIDs keep an id inside the path of the API.
var paymentIDs = regexp.MustCompile(`^[0-9A-Za-z-]{1,64}$`)

func paymentByID(ctx context.Context, c *provider.Call, id string) (payment, error) {
	if !paymentIDs.MatchString(id) {
		return payment{}, provider.BadRequest("external_id is not a YooKassa payment id")
	}
	var p payment
	if err := ask(ctx, c, http.MethodGet, "/payments/"+id, "", nil, &p); err != nil {
		return payment{}, err
	}
	if p.ID != id {
		return payment{}, provider.ProviderUnavailable("YooKassa answered about another payment")
	}
	return p, nil
}

// Status takes what it does not know, and waiting_for_capture, for pending. The amount is
// YooKassa's, for the panel to compare.
func (yooKassa) Status(ctx context.Context, c *provider.Call, externalID string) (provider.Status, error) {
	p, err := paymentByID(ctx, c, externalID)
	if err != nil {
		return provider.Status{}, err
	}
	minor, ok := provider.ParseMinor(p.Amount.Value)
	if !ok || p.Amount.Currency == "" {
		return provider.Status{}, provider.ProviderUnavailable("YooKassa gave a payment without a valid amount")
	}
	status := provider.StatusPending
	switch p.Status {
	case "succeeded":
		status = provider.StatusPaid
	case "canceled":
		status = provider.StatusCanceled
	}
	return provider.Status{Status: status, Amount: provider.Money{Minor: minor, Currency: p.Amount.Currency}}, nil
}

// Webhook goes by the address a notification came from, for YooKassa does not sign them. Payment
// events name the payment, the rest (refunds) are about no invoice.
func (yooKassa) Webhook(_ context.Context, _ *provider.Call, n provider.Notification) (string, error) {
	if !fromYooKassa(n.RemoteIP) {
		return "", provider.BadRequest("the notification does not come from YooKassa's addresses")
	}
	var notice struct {
		Event  string `json:"event"`
		Object struct {
			ID string `json:"id"`
		} `json:"object"`
	}
	if json.Unmarshal(n.Body, &notice) != nil || notice.Event == "" || notice.Object.ID == "" {
		return "", provider.BadRequest("not a YooKassa notification")
	}
	if !strings.HasPrefix(notice.Event, "payment.") {
		return "", nil
	}
	return notice.Object.ID, nil
}

// Refund asks for the payment first: the same number in another currency is another sum.
func (yooKassa) Refund(ctx context.Context, c *provider.Call, externalID string, amount provider.Money) error {
	p, err := paymentByID(ctx, c, externalID)
	if err != nil {
		return err
	}
	if p.Amount.Currency != amount.Currency {
		return provider.BadRequest("the refund is not in the currency of the payment")
	}
	body := map[string]any{"payment_id": p.ID, "amount": sum{Value: provider.FormatMinor(amount.Minor), Currency: amount.Currency}}
	var made struct {
		Status string `json:"status"` // pending | succeeded | canceled
	}
	if err := ask(ctx, c, http.MethodPost, "/refunds", refundKey(p.ID, amount.Minor), body, &made); err != nil {
		return err
	}
	switch made.Status {
	case "":
		return provider.ProviderUnavailable("YooKassa answered about no refund")
	case "canceled":
		return provider.Refused("yookassa_refund_canceled", "YooKassa canceled the refund")
	}
	return nil
}

// refundKey comes from the payment and the amount, so a refund asked for again gives the money back
// once. It is that of the adapter of protocol v1: a refund may be begun there and repeated here.
func refundKey(paymentID string, minor int64) string {
	digest := sha256.Sum256([]byte(paymentID + ":" + strconv.FormatInt(minor, 10)))
	return "mikan-refund-" + hex.EncodeToString(digest[:16])
}

// yooKassaNets are where YooKassa sends notifications from
// (https://yookassa.ru/developers/using-api/webhooks#ip).
var yooKassaNets = []netip.Prefix{
	netip.MustParsePrefix("185.71.76.0/27"),
	netip.MustParsePrefix("185.71.77.0/27"),
	netip.MustParsePrefix("77.75.153.0/25"),
	netip.MustParsePrefix("77.75.156.11/32"),
	netip.MustParsePrefix("77.75.156.35/32"),
	netip.MustParsePrefix("77.75.154.128/25"),
	netip.MustParsePrefix("2a02:5180::/32"),
}

func fromYooKassa(ip string) bool {
	a, err := netip.ParseAddr(ip)
	if err != nil {
		return false
	}
	a = a.Unmap() // a panel that listens on IPv6 sees an IPv4 sender as ::ffff:<address>
	return slices.ContainsFunc(yooKassaNets, func(n netip.Prefix) bool { return n.Contains(a) })
}
