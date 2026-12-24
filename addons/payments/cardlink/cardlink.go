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

	"github.com/getmikan/marketplace/addons/internal/provider"
)

// cardlink is the Cardlink API (https://cardlink.link/reference/api): every request carries the
// merchant's Bearer token, which the panel puts in, requests are form-encoded, answers are JSON. A bill
// is an invoice: POST /bill/create makes it, GET /bill/status tells about it.
type cardlink struct{}

const (
	api = "https://cardlink.link/api/v1"
	// tokenSecret is the name of the token in the manifest. The postbacks are signed with it too.
	tokenSecret = "api_token"
	// codeInvalid is Cardlink's HTTP 422, a request it found invalid.
	codeInvalid = "cardlink_http_422"
	// billTTL is how long a bill can be paid, in seconds: as long as the panel keeps an unpaid invoice.
	billTTL = 24 * 60 * 60
	// descriptionMax is how many characters of a description Cardlink takes.
	descriptionMax = 255
)

// The statuses of a payment that has come in whole.
const (
	statusSuccess  = "SUCCESS"
	statusOverpaid = "OVERPAID"
)

// returnKeys are where the payer goes after paying or failing to: all three get return_url.
var returnKeys = []string{"success_url", "fail_url", "return_url"}

var (
	// billRe is the id of a bill.
	billRe = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
	// errorRe is the key Cardlink puts into "message" when it refuses: api:error.bill_not_found.
	errorRe = regexp.MustCompile(`^api:error\.([a-z_.-]{1,48})$`)
)

// call sends one request with the token and reads the answer into answer. A GET carries form as its
// query, a POST as its body.
func call(ctx context.Context, c *provider.Call, method, path string, form url.Values, answer any) error {
	r := provider.Request{Method: method, URL: api + path, Header: map[string]string{"Accept": "application/json"}, Secrets: []string{tokenSecret}}
	switch {
	case method != http.MethodGet:
		r.Header["Content-Type"] = "application/x-www-form-urlencoded"
		r.Body = []byte(form.Encode())
	case len(form) > 0:
		r.URL += "?" + form.Encode()
	}
	resp, err := c.Fetch(ctx, r)
	if err != nil {
		return err
	}
	if err := refusalOf(resp); err != nil {
		return err
	}
	if json.Unmarshal(resp.Body, answer) != nil {
		return provider.ProviderUnavailable("Cardlink gave an unexpected answer")
	}
	return nil
}

// refusalOf is the error of an answer, nil for a good one.
func refusalOf(resp provider.Response) error {
	key, refused := refusalKey(resp.Body)
	switch {
	case resp.Status == http.StatusUnauthorized:
		return provider.BadCredentials("Cardlink refused the API token").At(tokenSecret, nil)
	case resp.Status == http.StatusNotFound || key == "bill_not_found":
		return provider.NotFound("Cardlink has no such bill")
	case resp.Status == http.StatusTooManyRequests || resp.Status >= http.StatusInternalServerError:
		return provider.ProviderUnavailable(fmt.Sprintf("Cardlink answered HTTP %d", resp.Status))
	case resp.Status == http.StatusUnprocessableEntity:
		return provider.Refused(codeInvalid, "Cardlink refused the request as invalid (HTTP 422)")
	case key != "":
		return provider.Refused("cardlink_"+key, fmt.Sprintf("Cardlink refused the request: %s (HTTP %d)", key, resp.Status))
	case resp.Status/100 != 2:
		return provider.Refused("cardlink_http_"+strconv.Itoa(resp.Status), fmt.Sprintf("Cardlink refused the request (HTTP %d)", resp.Status))
	case refused:
		return provider.Refused("cardlink_refused", "Cardlink refused the request")
	}
	return nil
}

// refusalKey reads a refusal, {"success": false, "message": "api:error.<key>"}. It comes mostly as 403:
// for a missing bill, a foreign shop and an address outside the allowlist alike. Only the key is passed
// on, never the rest of the message.
func refusalKey(body []byte) (key string, refused bool) {
	var res struct {
		Success json.RawMessage `json:"success"`
		Message string          `json:"message"`
	}
	_ = json.Unmarshal(body, &res) // what is no JSON is no refusal, and call says what it is
	if m := errorRe.FindStringSubmatch(res.Message); m != nil {
		key = strings.NewReplacer(".", "_", "-", "_").Replace(m[1])
	}
	success := string(res.Success)
	return key, success == "false" || success == `"false"`
}

// Check reads the merchant's balances, the one call that needs nothing but the token. The shop ID is
// checked by the first bill: a wrong one is refused as cardlink_shop_not_found or
// cardlink_access_denied.
func (cardlink) Check(ctx context.Context, c *provider.Call) error {
	return call(ctx, c, http.MethodGet, "/merchant/balance", nil, &struct{}{})
}

// CreateInvoice opens a one-time bill. Cardlink has no idempotency keys, and its lookup by order cannot
// be relied on (README), so a retried request can open a second bill; only the one the panel stored is
// ever checked or shown to the payer.
func (cardlink) CreateInvoice(ctx context.Context, c *provider.Call, r provider.InvoiceRequest) (provider.Invoice, error) {
	form := billOf(c.Settings, r)
	made, err := createBill(ctx, c, form)
	if r.ReturnURL == "" || !isInvalid(err) {
		return made, err
	}
	// Cardlink takes these URLs only on the domain the shop was registered with. A shop on another
	// domain gets the bill without them: the payer stays on Cardlink's page, and the panel still hears of
	// the payment from the postback. Both attempts are logged, so a 422 for another reason (the amount,
	// the currency) stays visible.
	c.Log.Warn("cardlink refused the bill with the return URLs as invalid, trying without them", "payment_id", r.PaymentID)
	for _, key := range returnKeys {
		form.Del(key)
	}
	made, err = createBill(ctx, c, form)
	if isInvalid(err) {
		c.Log.Warn("cardlink refused the bill without the return URLs as well", "payment_id", r.PaymentID)
		return provider.Invoice{}, provider.Refused(codeInvalid, "Cardlink refused the bill as invalid, with the return URLs and without them (HTTP 422)")
	}
	return made, err
}

func isInvalid(err error) bool {
	var refused *provider.Error
	return errors.As(err, &refused) && refused.Code == codeInvalid
}

// billOf is the form of a bill.
func billOf(s provider.Settings, r provider.InvoiceRequest) url.Values {
	form := url.Values{
		"amount":      {provider.FormatMinor(r.Amount.Minor)},
		"currency_in": {r.Amount.Currency},
		"shop_id":     {s.String("shop_id")},
		"order_id":    {r.IdempotencyKey},
		"type":        {"normal"},
		"ttl":         {strconv.Itoa(billTTL)},
	}
	if description := provider.Truncate(strings.TrimSpace(r.Description), descriptionMax); description != "" {
		form.Set("description", description)
	}
	if method := s.String("method"); method != "" {
		form.Set("payment_method", method)
	}
	if s.Bool("payer_pays_commission") {
		form.Set("payer_pays_commission", "1")
	}
	if r.ReturnURL != "" {
		for _, key := range returnKeys {
			form.Set(key, r.ReturnURL)
		}
	}
	return form
}

func createBill(ctx context.Context, c *provider.Call, form url.Values) (provider.Invoice, error) {
	var res struct {
		ID   string `json:"bill_id"`
		Page string `json:"link_page_url"`
		Link string `json:"link_url"`
	}
	if err := call(ctx, c, http.MethodPost, "/bill/create", form, &res); err != nil {
		return provider.Invoice{}, err
	}
	link := res.Page
	if link == "" {
		link = res.Link
	}
	if !billRe.MatchString(res.ID) || !httpsURL(link) {
		return provider.Invoice{}, provider.ProviderUnavailable("Cardlink gave no payment link")
	}
	return provider.Invoice{ExternalID: res.ID, PayURL: link}, nil
}

func httpsURL(s string) bool {
	u, err := url.Parse(s)
	return err == nil && u.Scheme == "https" && u.Host != ""
}

// Status: SUCCESS and OVERPAID → paid; a bill that is no longer active → canceled; the rest pending.
// FAIL alone is not canceled: a failed attempt leaves the bill open, and the payer may try another card
// on the same link. UNDERPAID stays pending as well: the amount Cardlink gives is the bill's, not what
// arrived, so calling it paid would say more came than did.
func (cardlink) Status(ctx context.Context, c *provider.Call, externalID string) (provider.Status, error) {
	if !billRe.MatchString(externalID) {
		return provider.Status{}, provider.BadRequest("external_id is not a Cardlink bill id")
	}
	var res struct {
		Status   string      `json:"status"`
		Active   *bool       `json:"active"`
		Amount   json.Number `json:"amount"`
		Currency string      `json:"currency_in"`
	}
	if err := call(ctx, c, http.MethodGet, "/bill/status", url.Values{"id": {externalID}}, &res); err != nil {
		return provider.Status{}, err
	}
	amount, ok := parseAmount(res.Amount.String())
	if !ok || res.Currency == "" {
		return provider.Status{}, provider.ProviderUnavailable("Cardlink gave a bill without an amount")
	}
	status := provider.StatusPending
	switch {
	case isPaid(res.Status):
		status = provider.StatusPaid
	case res.Active != nil && !*res.Active:
		status = provider.StatusCanceled
	}
	return provider.Status{Status: status, Amount: provider.Money{Minor: amount, Currency: strings.ToUpper(res.Currency)}}, nil
}

func isPaid(status string) bool { return status == statusSuccess || status == statusOverpaid }

// parseAmount reads Cardlink's amount, which may come with more decimals than two (93988.37000000):
// past the cents only zeros may follow.
func parseAmount(s string) (int64, bool) {
	if whole, frac, ok := strings.Cut(s, "."); ok && len(frac) > 2 {
		if strings.Trim(frac[2:], "0") != "" {
			return 0, false
		}
		s = whole + "." + frac[:2]
	}
	return provider.ParseMinor(s)
}

// signedFields are what each of Cardlink's postbacks signs, followed by the API token: a payment, a
// payout or a P2P deal, a refund, a chargeback.
var signedFields = [][]string{
	{"OutSum", "InvId"},
	{"Amount", "TrsId"},
	{"Amount", "Currency", "BillId", "PaymentId", "Id"},
	{"BillId", "PaymentId", "Id"},
}

const (
	// paymentPostback is the index of the payment in signedFields.
	paymentPostback = 0
	// unsignedPostback is that of a form no formula signs.
	unsignedPostback = -1
)

// Webhook has the panel check the postback's SignatureValue, strtoupper(md5(<fields>:api_token)), then
// names the bill (TrsId) of a SUCCESS or OVERPAID payment. A postback signed as anything else (a P2P
// deal shares the Result URL) or with another payment status is ignored; only a form no formula signs is
// bad_request.
func (cardlink) Webhook(ctx context.Context, c *provider.Call, n provider.Notification) (string, error) {
	form, err := url.ParseQuery(string(n.Body))
	if err != nil {
		return "", provider.BadRequest("not a Cardlink postback")
	}
	kind, err := signedAs(ctx, c, form)
	switch {
	case err != nil:
		return "", err
	case kind == unsignedPostback:
		return "", provider.BadRequest("the postback signature does not match the API token")
	case kind != paymentPostback || !isPaid(form.Get("Status")):
		return "", nil
	}
	id := form.Get("TrsId")
	if !billRe.MatchString(id) {
		return "", provider.BadRequest("a paid postback without a bill")
	}
	return id, nil
}

// signedAs is the index in signedFields of the formula the form's signature matches, unsignedPostback
// for none. A formula the form lacks a field of cannot have signed it, so the panel is not asked about
// it: a notification has few checks of a signature.
func signedAs(ctx context.Context, c *provider.Call, form url.Values) (int, error) {
	for kind, fields := range signedFields {
		data, whole := valuesOf(form, fields)
		if !whole {
			continue
		}
		valid, err := c.Verify(ctx, tokenSecret, provider.MD5ColonSecret, form.Get("SignatureValue"), []byte(data))
		if err != nil {
			return unsignedPostback, err
		}
		if valid {
			return kind, nil
		}
	}
	return unsignedPostback, nil
}

// valuesOf joins the values of fields as Cardlink signs them; whole is false when the form lacks one.
func valuesOf(form url.Values, fields []string) (data string, whole bool) {
	values := make([]string, 0, len(fields))
	for _, field := range fields {
		if !form.Has(field) {
			return "", false
		}
		values = append(values, form.Get(field))
	}
	return strings.Join(values, ":"), true
}
