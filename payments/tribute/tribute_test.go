package main

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/getmikan/marketplace/internal/adapter"
	"github.com/getmikan/marketplace/internal/catalog"
)

const (
	apiKey = "trb_KEY-for-tests_7f3a9c"
	token  = "adapter-token-for-tests"
	buyer  = int64(7012345678)
)

// fakeTribute answers like Tribute's API with the products the test put in it.
type fakeTribute struct {
	mu       sync.Mutex
	products []product
	calls    int
	fail     int // a status every call is answered with; 0: none
}

func (f *fakeTribute) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	answer := func(status int, v any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(v)
	}
	if r.Method != http.MethodGet {
		answer(http.StatusMethodNotAllowed, map[string]string{"error": "error_bad_request", "message": "GET only"})
		return
	}
	if r.Header.Get("Api-Key") != apiKey {
		answer(http.StatusUnauthorized, map[string]string{"error": "no_access", "message": "Invalid API key"})
		return
	}
	if f.fail != 0 {
		answer(f.fail, map[string]string{"error": "error_not_permitted", "message": "Access denied for " + apiKey})
		return
	}
	if r.URL.Path == "/products" {
		q := r.URL.Query()
		page, _ := strconv.Atoi(q.Get("page"))
		size, _ := strconv.Atoi(q.Get("size"))
		if page < 1 || size < 1 || size > 100 {
			answer(http.StatusBadRequest, map[string]string{"error": "error_bad_request", "message": "bad page"})
			return
		}
		all := []product{}
		for _, p := range f.products {
			if q.Get("type") == "" || p.Type == q.Get("type") {
				all = append(all, p)
			}
		}
		rows := []product{}
		if from := (page - 1) * size; from < len(all) {
			rows = all[from:min(from+size, len(all))]
		}
		answer(http.StatusOK, map[string]any{"rows": rows, "meta": map[string]any{"total": len(all), "offset": page, "limit": size}})
		return
	}
	if id, ok := strings.CutPrefix(r.URL.Path, "/products/"); ok {
		for _, p := range f.products {
			if strconv.FormatInt(p.ID, 10) == id {
				answer(http.StatusOK, p)
				return
			}
		}
	}
	answer(http.StatusNotFound, map[string]string{"error": "error_not_found", "message": "Product not found"})
}

func (f *fakeTribute) failWith(status int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.fail = status
}

func (f *fakeTribute) replace(ps ...product) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.products = ps
}

func (f *fakeTribute) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

func (f *fakeTribute) set(id, amount int64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := range f.products {
		if f.products[i].ID == id {
			f.products[i].Amount = amount
		}
	}
}

func (f *fakeTribute) remove(id int64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := range f.products {
		if f.products[i].ID == id {
			f.products = append(f.products[:i], f.products[i+1:]...)
			return
		}
	}
}

func digital(id, amount int64, currency, status string) product {
	return product{ID: id, Type: "digital", Amount: amount, Currency: currency, Status: status,
		Link: "https://t.me/tribute/app?startapp=p" + strconv.FormatInt(id, 10), WebLink: "https://web.tribute.tg/p/" + strconv.FormatInt(id, 10)}
}

// clock is the time the adapter sees; the tests move it.
type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *clock) add(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

type env struct {
	t     *testing.T
	fake  *fakeTribute
	api   string
	hc    *http.Client
	clock *clock
	h     http.Handler
	logs  *bytes.Buffer
}

func newEnv(t *testing.T) *env {
	t.Helper()
	e := &env{t: t, logs: &bytes.Buffer{}, clock: &clock{t: time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)}, fake: &fakeTribute{products: []product{
		digital(11, 19900, "RUB", "approved"),
		digital(12, 19900, "rub", "approved"),
		digital(13, 49900, "RUB", "approved"),
		digital(14, 9900, "RUB", "pending"),
		digital(15, 29900, "RUB", "rejected"),
		{ID: 16, Type: "physical", Amount: 29900, Currency: "RUB", Status: "approved", Link: "https://t.me/tribute/app?startapp=p16"},
		{ID: 17, Type: "digital", Amount: 59900, Currency: "RUB", Status: "approved", WebLink: "https://web.tribute.tg/p/17"},
		digital(18, 500, "USD", "approved"),
	}}}
	srv := httptest.NewServer(e.fake)
	t.Cleanup(srv.Close)
	e.api, e.hc = srv.URL, srv.Client()
	e.restart()
	t.Cleanup(func() {
		if strings.Contains(e.logs.String(), apiKey) {
			t.Error("the API key is in the log")
		}
	})
	return e
}

// restart is a new run of the adapter: what it remembered is gone.
func (e *env) restart() {
	e.t.Helper()
	m, err := catalog.ParseManifest(manifestJSON)
	if err != nil {
		e.t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(e.logs, nil))
	e.h, err = adapter.NewHandler(newTribute(e.api, e.hc, m, log, e.clock.now), token, log)
	if err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) call(method, path string, body any) (int, map[string]any) {
	e.t.Helper()
	raw, _ := json.Marshal(body)
	if body == nil {
		raw = nil
	}
	r := httptest.NewRequest(method, path, bytes.NewReader(raw))
	r.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	e.h.ServeHTTP(w, r)
	var out map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		e.t.Fatalf("%s %s: not JSON: %q", method, path, w.Body.String())
	}
	return w.Code, out
}

func settings() map[string]any { return map[string]any{"api_key": apiKey} }

func order(payment, amount int64, currency string) map[string]any {
	return map[string]any{"settings": settings(), "payment_id": payment, "idempotency_key": "mikan-" + strconv.FormatInt(payment, 10),
		"amount": amount, "currency": currency, "description": "VPN · Месяц", "return_url": "https://t.me/mikan_bot",
		"webhook_url": "https://panel.example.com/s9Hj/pay/addon/tribute/tok", "tg_id": buyer}
}

func (e *env) invoice(req map[string]any) (string, string) {
	e.t.Helper()
	code, out := e.call(http.MethodPost, "/v1/invoices", req)
	if code != http.StatusOK {
		e.t.Fatalf("invoice: %d %v", code, out)
	}
	return out["external_id"].(string), out["pay_url"].(string)
}

func (e *env) status(ext string) (int, map[string]any) {
	return e.call(http.MethodPost, "/v1/status", map[string]any{"settings": settings(), "external_id": ext})
}

func sign(key, body string) string {
	m := hmac.New(sha256.New, []byte(key))
	m.Write([]byte(body))
	return hex.EncodeToString(m.Sum(nil))
}

// purchase is Tribute's notification of a digital product bought.
func purchase(product, id, tg int64) string {
	return fmt.Sprintf(`{"name":"new_digital_product","created_at":"2026-12-13T10:00:01.33246Z","sent_at":"2026-12-13T10:00:01.542279448Z",`+
		`"payload":{"product_id":%d,"product_name":"VPN · Месяц","amount":19900,"currency":"rub","purchase_id":%d,"transaction_id":234567,`+
		`"purchase_created_at":"2026-12-13T10:00:01.33246Z","user_id":31,"trb_user_id":"trb-31","telegram_user_id":%d,"telegram_username":"buyer"}}`,
		product, id, tg)
}

func (e *env) webhook(body string, headers map[string][]string) (int, map[string]any) {
	return e.call(http.MethodPost, "/v1/webhook", map[string]any{"settings": settings(), "remote_ip": "203.0.113.7",
		"headers": headers, "body": []byte(body)})
}

// signed delivers a notification signed with the API key, as Tribute does.
func (e *env) signed(body string) (int, map[string]any) {
	return e.webhook(body, map[string][]string{"trbt-signature": {sign(apiKey, body)}})
}

func wantError(t *testing.T, code int, out map[string]any, wantCode int, wantErr string) {
	t.Helper()
	if code != wantCode || out["code"] != wantErr {
		t.Fatalf("got %d %v, want %d %s", code, out, wantCode, wantErr)
	}
}

func wantStatus(t *testing.T, code int, out map[string]any, status string, amount int64, currency string) {
	t.Helper()
	if code != http.StatusOK || out["status"] != status || out["amount"] != float64(amount) || out["currency"] != currency {
		t.Fatalf("got %d %v, want %s %d %s", code, out, status, amount, currency)
	}
}

func TestInfo(t *testing.T) {
	e := newEnv(t)
	m, err := catalog.ParseManifest(manifestJSON)
	if err != nil {
		t.Fatal(err)
	}
	code, out := e.call(http.MethodGet, "/v1/info", nil)
	if code != http.StatusOK || out["id"] != "tribute" || out["protocol"] != 1.0 || out["version"] != m.Version {
		t.Fatalf("info: %d %v", code, out)
	}
	if got, _ := json.Marshal(out["capabilities"]); string(got) != `["webhook","telegram_buyer"]` {
		t.Fatalf("capabilities: %s", got)
	}
	settings, _ := json.Marshal(out["settings"])
	if !strings.Contains(string(settings), `"key":"api_key"`) || !strings.Contains(string(settings), `"secret":true`) ||
		!strings.Contains(string(settings), `"key":"products"`) {
		t.Fatalf("settings: %s", settings)
	}
	// No refund capability, no refunds.
	code, out = e.call(http.MethodPost, "/v1/refund", map[string]any{"settings": map[string]any{"api_key": apiKey}, "external_id": "11.1.1", "amount": 100})
	wantError(t, code, out, http.StatusNotFound, adapter.CodeNotFound)
}

func TestCheck(t *testing.T) {
	e := newEnv(t)
	check := func(s map[string]any) (int, map[string]any) {
		return e.call(http.MethodPost, "/v1/check", map[string]any{"settings": s})
	}
	if code, out := check(settings()); code != http.StatusOK || len(out) != 0 {
		t.Fatalf("good key: %d %v", code, out)
	}
	code, out := check(map[string]any{"api_key": "trb_wrong"})
	wantError(t, code, out, http.StatusUnprocessableEntity, adapter.CodeBadCredentials)
	code, out = check(map[string]any{"api_key": "has space"})
	wantError(t, code, out, http.StatusUnprocessableEntity, adapter.CodeBadSettings)
	if code, out := check(map[string]any{"api_key": apiKey, "products": "12, 11,13"}); code != http.StatusOK {
		t.Fatalf("products named: %d %v", code, out)
	}
	for _, products := range []string{"11,99", "14", "15", "16", "11;12", "eleven"} {
		code, out := check(map[string]any{"api_key": apiKey, "products": products})
		wantError(t, code, out, http.StatusUnprocessableEntity, adapter.CodeBadSettings)
	}
	// A refusal with a code passes on only the code.
	e.fake.failWith(http.StatusForbidden)
	code, out = check(settings())
	wantError(t, code, out, http.StatusUnprocessableEntity, "tribute_not_permitted")
	e.fake.failWith(http.StatusTooManyRequests)
	code, out = check(settings())
	wantError(t, code, out, http.StatusBadGateway, adapter.CodeProviderUnavailable)
}

func TestCreateInvoice(t *testing.T) {
	e := newEnv(t)
	// The oldest approved digital product of the price: product 11, though 12's currency is
	// written in lowercase.
	ext, link := e.invoice(order(4217, 19900, "RUB"))
	if ext != "11.7012345678.4217" || link != "https://t.me/tribute/app?startapp=p11" {
		t.Fatalf("invoice: %s %s", ext, link)
	}
	// The same request is the same invoice: nothing is made at Tribute.
	if again, _ := e.invoice(order(4217, 19900, "RUB")); again != ext {
		t.Fatalf("retry: %s", again)
	}
	// Only the products the admin named.
	req := order(4218, 19900, "RUB")
	req["settings"] = map[string]any{"api_key": apiKey, "products": "12,13"}
	if ext, link := e.invoice(req); ext != "12.7012345678.4218" || link != "https://t.me/tribute/app?startapp=p12" {
		t.Fatalf("named products: %s %s", ext, link)
	}
	// A product without a Telegram link is paid in the browser; dollars are products in dollars.
	if _, link := e.invoice(order(4219, 59900, "RUB")); link != "https://web.tribute.tg/p/17" {
		t.Fatalf("web link: %s", link)
	}
	if ext, _ := e.invoice(order(4220, 500, "USD")); ext != "18.7012345678.4220" {
		t.Fatalf("dollars: %s", ext)
	}
	// No product of the price: pending (14), rejected (15) and physical (16) ones do not count.
	for _, amount := range []int64{9900, 29900, 15000} {
		code, out := e.call(http.MethodPost, "/v1/invoices", order(4221, amount, "RUB"))
		wantError(t, code, out, http.StatusUnprocessableEntity, "tribute_no_product")
	}
	req = order(4222, 49900, "RUB")
	req["settings"] = map[string]any{"api_key": apiKey, "products": "11"}
	code, out := e.call(http.MethodPost, "/v1/invoices", req)
	wantError(t, code, out, http.StatusUnprocessableEntity, "tribute_no_product")
	// Without the buyer's Telegram account there is no invoice.
	req = order(4223, 19900, "RUB")
	delete(req, "tg_id")
	code, out = e.call(http.MethodPost, "/v1/invoices", req)
	wantError(t, code, out, http.StatusBadRequest, adapter.CodeBadRequest)
	if strings.Contains(e.logs.String(), "VPN") {
		t.Fatal("the description is in the log")
	}
}

func TestProductsPaged(t *testing.T) {
	e := newEnv(t)
	ps := []product{}
	for i := range int64(150) {
		ps = append(ps, digital(1000+i, 100000+i, "RUB", "approved"))
	}
	e.fake.replace(ps...)
	if ext, _ := e.invoice(order(1, 100149, "RUB")); ext != "1149.7012345678.1" {
		t.Fatalf("a product on the second page: %s", ext)
	}
}

func TestPurchasePaysInvoice(t *testing.T) {
	e := newEnv(t)
	ext, _ := e.invoice(order(4217, 19900, "RUB"))
	code, out := e.status(ext)
	wantStatus(t, code, out, adapter.StatusPending, 19900, "RUB")

	body := purchase(11, 78901, buyer)
	if code, out := e.signed(body); code != http.StatusOK || out["external_id"] != ext {
		t.Fatalf("purchase: %d %v", code, out)
	}
	code, out = e.status(ext)
	wantStatus(t, code, out, adapter.StatusPaid, 19900, "RUB")
	// Tribute sends it again: the same invoice.
	if code, out := e.signed(body); code != http.StatusOK || out["external_id"] != ext {
		t.Fatalf("again: %d %v", code, out)
	}
	// The header's name in any case.
	if code, out := e.webhook(body, map[string][]string{"Trbt-Signature": {strings.ToUpper(sign(apiKey, body))}}); code != http.StatusOK || out["external_id"] != ext {
		t.Fatalf("header case: %d %v", code, out)
	}
	if strings.Contains(e.logs.String(), "trb-31") {
		t.Fatal("the notification is in the log")
	}
}

func TestPurchaseNames(t *testing.T) {
	e := newEnv(t)
	ext, _ := e.invoice(order(4217, 19900, "RUB"))
	// The event as the webhooks page writes it, and ids as strings.
	body := `{"name":"newDigitalProduct","payload":{"product_id":"11","purchase_id":"5","telegram_user_id":"7012345678"}}`
	if code, out := e.signed(body); code != http.StatusOK || out["external_id"] != ext {
		t.Fatalf("camelCase: %d %v", code, out)
	}
}

func TestForgedWebhook(t *testing.T) {
	e := newEnv(t)
	e.invoice(order(4217, 19900, "RUB"))
	body := purchase(11, 78901, buyer)
	sig := sign(apiKey, body)
	for name, h := range map[string]map[string][]string{
		"no signature":     {},
		"another key":      {"trbt-signature": {sign("trb_other", body)}},
		"not hex":          {"trbt-signature": {"zz"}},
		"another body":     {"trbt-signature": {sign(apiKey, body+" ")}},
		"truncated digest": {"trbt-signature": {sig[:32]}},
		"other header":     {"X-Signature": {sig}},
	} {
		if code, out := e.webhook(body, h); code != http.StatusBadRequest || out["code"] != adapter.CodeBadRequest {
			t.Fatalf("%s: %d %v", name, code, out)
		}
	}
	for _, junk := range []string{`[1,2]`, `{}`, `{"name":"new_digital_product","payload":{"purchase_id":5}}`, `not json`} {
		code, out := e.signed(junk)
		wantError(t, code, out, http.StatusBadRequest, adapter.CodeBadRequest)
	}
	// Nothing forged paid it.
	code, out := e.status("11.7012345678.4217")
	wantStatus(t, code, out, adapter.StatusPending, 19900, "RUB")
}

func TestIgnoredWebhook(t *testing.T) {
	e := newEnv(t)
	e.clock.add(warmup)
	ext, _ := e.invoice(order(4217, 19900, "RUB"))
	for name, body := range map[string]string{
		"donation":       `{"name":"new_donation","payload":{"donation_request_id":3,"amount":19900,"currency":"rub","telegram_user_id":7012345678}}`,
		"subscription":   `{"name":"new_subscription","payload":{"subscription_id":3,"price":19900,"amount":17910,"currency":"rub","telegram_user_id":7012345678}}`,
		"refund":         `{"name":"digital_product_refunded","payload":{"product_id":11,"purchase_id":78901,"refund_reason":"telegram_refund","telegram_user_id":7012345678}}`,
		"another buyer":  purchase(11, 78902, 555),
		"another price":  purchase(13, 78903, buyer),
		"no buyer":       `{"name":"new_digital_product","payload":{"product_id":11,"purchase_id":78904}}`,
		"null buyer":     `{"name":"new_digital_product","payload":{"product_id":11,"purchase_id":78905,"telegram_user_id":null}}`,
		"physical order": `{"name":"physical_order_created","payload":{"order_id":3,"total":19900,"currency":"rub","telegram_user_id":7012345678}}`,
	} {
		if code, out := e.signed(body); code != http.StatusOK || len(out) != 0 {
			t.Fatalf("%s: %d %v", name, code, out)
		}
	}
	if !strings.Contains(e.logs.String(), "matches no open invoice") {
		t.Fatalf("a purchase without an invoice is not in the log: %s", e.logs)
	}
	// A product the admin did not name pays nothing, though it is the invoice's.
	code, out := e.call(http.MethodPost, "/v1/webhook", map[string]any{"settings": map[string]any{"api_key": apiKey, "products": "12"},
		"headers": map[string][]string{"trbt-signature": {sign(apiKey, purchase(11, 78906, buyer))}}, "body": []byte(purchase(11, 78906, buyer))})
	if code != http.StatusOK || len(out) != 0 {
		t.Fatalf("a product not named: %d %v", code, out)
	}
	code, out = e.status(ext)
	wantStatus(t, code, out, adapter.StatusPending, 19900, "RUB")
}

// Each purchase pays one invoice of its buyer for its product, the newest unpaid first.
func TestPurchasesOneEach(t *testing.T) {
	e := newEnv(t)
	e.clock.add(warmup)
	older, _ := e.invoice(order(10, 19900, "RUB"))
	newer, _ := e.invoice(order(11, 19900, "RUB"))
	other := order(12, 19900, "RUB")
	other["tg_id"] = 555
	others, _ := e.invoice(other)
	for i, want := range []string{newer, older, ""} {
		code, out := e.signed(purchase(11, int64(100+i), buyer))
		if got, _ := out["external_id"].(string); code != http.StatusOK || got != want {
			t.Fatalf("purchase %d: %d %v, want %q", i, code, out, want)
		}
	}
	for ext, want := range map[string]string{older: adapter.StatusPaid, newer: adapter.StatusPaid, others: adapter.StatusPending} {
		code, out := e.status(ext)
		wantStatus(t, code, out, want, 19900, "RUB")
	}
}

// A restarted adapter learns of an open invoice when the panel asks about it; until then,
// in its first minutes, it has Tribute send a purchase again.
func TestRestart(t *testing.T) {
	e := newEnv(t)
	ext, _ := e.invoice(order(4217, 19900, "RUB"))
	e.clock.add(time.Hour)
	e.restart()
	body := purchase(11, 78901, buyer)
	code, out := e.signed(body)
	wantError(t, code, out, http.StatusBadGateway, adapter.CodeProviderUnavailable)

	// The panel asks: the price is Tribute's again.
	calls := e.fake.count()
	code, out = e.status(ext)
	wantStatus(t, code, out, adapter.StatusPending, 19900, "RUB")
	if n := e.fake.count(); n != calls+1 {
		t.Fatalf("asked Tribute %d times for the price", n-calls)
	}
	e.status(ext)
	if e.fake.count() != calls+1 {
		t.Fatal("the price of a known invoice is asked again")
	}
	if code, out := e.signed(body); code != http.StatusOK || out["external_id"] != ext {
		t.Fatalf("sent again: %d %v", code, out)
	}
	code, out = e.status(ext)
	wantStatus(t, code, out, adapter.StatusPaid, 19900, "RUB")

	// Past its first minutes, a purchase without an invoice is not sent again.
	e.clock.add(warmup)
	if code, out := e.signed(purchase(11, 78902, buyer)); code != http.StatusOK || len(out) != 0 {
		t.Fatalf("no invoice: %d %v", code, out)
	}
	// A pending invoice whose price Tribute cannot give still answers.
	e.restart()
	e.fake.failWith(http.StatusInternalServerError)
	code, out = e.status("11.7012345678.5000")
	if code != http.StatusOK || out["status"] != adapter.StatusPending {
		t.Fatalf("pending without a price: %d %v", code, out)
	}
}

// A paid invoice has the price its product has at Tribute when the panel asks.
func TestPaidAmount(t *testing.T) {
	e := newEnv(t)
	ext, _ := e.invoice(order(4217, 19900, "RUB"))
	e.signed(purchase(11, 78901, buyer))
	e.fake.set(11, 14900)
	code, out := e.status(ext)
	wantStatus(t, code, out, adapter.StatusPaid, 14900, "RUB")
	// Deleted since: the price it had when the invoice was made.
	e.fake.set(11, 19900)
	e.status(ext)
	e.fake.remove(11)
	code, out = e.status(ext)
	wantStatus(t, code, out, adapter.StatusPaid, 19900, "RUB")
	// An adapter that never knew the price cannot say what was paid.
	ext2 := "12.7012345678.4218"
	e.restart()
	e.status(ext2)
	e.fake.remove(12)
	e.signed(purchase(12, 78902, buyer))
	code, out = e.status(ext2)
	if code != http.StatusOK || out["status"] != adapter.StatusPaid {
		// 12 was priced when the panel asked, before it went.
		t.Fatalf("known price: %d %v", code, out)
	}
	e.restart()
	e.status("13.7012345678.4219")
	e.fake.replace()
	e.restart()
	e.status("13.7012345678.4219")
	e.signed(purchase(13, 78903, buyer))
	code, out = e.status("13.7012345678.4219")
	wantError(t, code, out, http.StatusUnprocessableEntity, "tribute_product_gone")
	// Tribute down: asked again later.
	e.fake.replace(digital(13, 49900, "RUB", "approved"))
	e.fake.failWith(http.StatusBadGateway)
	code, out = e.status("13.7012345678.4219")
	wantError(t, code, out, http.StatusBadGateway, adapter.CodeProviderUnavailable)
	e.fake.failWith(0)
	code, out = e.status("13.7012345678.4219")
	wantStatus(t, code, out, adapter.StatusPaid, 49900, "RUB")
}

func TestStatusExternalID(t *testing.T) {
	e := newEnv(t)
	for _, ext := range []string{"11", "11.7012345678", "11.7012345678.4217.1", "a.b.c", "11.0.4217", "1234567890123456789.1.1", "../11.1.1"} {
		code, out := e.status(ext)
		wantError(t, code, out, http.StatusBadRequest, adapter.CodeBadRequest)
	}
}

func TestBookForgets(t *testing.T) {
	c := &clock{t: time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)}
	b := newBook(c.now)
	paid := invoice{product: 11, tg: buyer, payment: 1}
	b.open(paid, 19900, "RUB")
	if ext, ok := b.pay(5, buyer, 11); !ok || ext != paid.ext() {
		t.Fatalf("pay: %s %v", ext, ok)
	}
	open := invoice{product: 11, tg: buyer, payment: 2}
	b.open(open, 19900, "RUB")
	// The panel keeps asking about the open one; the paid one it asks no more about.
	for range 30 {
		c.add(time.Hour)
		b.learn(open)
	}
	if _, ok := b.invoices[paid.ext()]; ok {
		t.Fatal("a paid invoice is kept past keep")
	}
	if _, ok := b.purchases[5]; ok {
		t.Fatal("its purchase is kept")
	}
	if ext, ok := b.pay(6, buyer, 11); !ok || ext != open.ext() {
		t.Fatalf("the open invoice: %s %v", ext, ok)
	}

	// Past maxEntries the least lately seen goes.
	b = newBook(c.now)
	for i := range int64(maxEntries + 10) {
		c.add(time.Millisecond)
		b.learn(invoice{product: 11, tg: i + 1, payment: i + 1})
	}
	if len(b.invoices) > maxEntries {
		t.Fatalf("%d invoices", len(b.invoices))
	}
	if _, ok := b.invoices[invoice{product: 11, tg: 1, payment: 1}.ext()]; ok {
		t.Fatal("the oldest invoice is kept")
	}
	if _, ok := b.invoices[invoice{product: 11, tg: maxEntries + 10, payment: maxEntries + 10}.ext()]; !ok {
		t.Fatal("the newest invoice is gone")
	}
}
