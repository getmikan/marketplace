package main

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	addon "github.com/Miroshka000/mikan/sdk/addon-go"

	"github.com/getmikan/marketplace/addons/internal/provider"
	"github.com/getmikan/marketplace/addons/internal/provider/providertest"
)

const (
	key    = "trb_example_key_saved"
	newKey = "trb_example_key_entered"
	buyer  = int64(7012345678)
	// The outcomes the panel asks again after, and those it does not.
	unavailable = "provider_unavailable (retry: true)"
	refused     = "bad_request (retry: false)"
	ignored     = "{}"
)

func run(ctx context.Context, opts ...addon.Option) error {
	return provider.Run(ctx, manifestJSON, build, opts...)
}

// runWarm works as an adapter that started long ago.
func runWarm(ctx context.Context, opts ...addon.Option) error {
	return provider.Run(ctx, manifestJSON, func(provider.Deps) provider.Provider { return newTribute(time.Now().Add(-warmup)) }, opts...)
}

// account is Tribute with the products of an author, by their ids.
type account struct {
	mu       sync.Mutex
	products map[int64]product
	instead  http.HandlerFunc // answers in place of the account, unless it is nil
}

func (a *account) answer(by http.HandlerFunc) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.instead = by
}

func (a *account) set(p product) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.products[p.ID] = p
}

func (a *account) remove(id int64) {
	a.mu.Lock()
	defer a.mu.Unlock()
	delete(a.products, id)
}

func (a *account) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	instead := a.instead
	a.mu.Unlock()
	if instead != nil {
		instead(w, r) // without the lock: it may wait
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	id, one := strings.CutPrefix(r.URL.Path, "/api/v1/products/")
	n, _ := strconv.ParseInt(id, 10, 64)
	p, known := a.products[n]
	switch {
	case r.Header.Get("Api-Key") != key:
		w.WriteHeader(http.StatusUnauthorized)
	case one && !known:
		w.WriteHeader(http.StatusNotFound)
	case one:
		_ = json.NewEncoder(w).Encode(p)
	default:
		rows := []product{}
		for _, p := range a.products {
			rows = append(rows, p)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"rows": rows, "meta": map[string]any{"total": len(rows)}})
	}
}

func digital(id, amount int64) product {
	return product{ID: id, Type: "digital", Amount: amount, Currency: "rub", Status: "approved", Link: fmt.Sprintf("https://t.me/tribute/app?startapp=p%d", id)}
}

// stand is a panel with the adapter's settings on it, and the author's account at Tribute.
type stand struct {
	*providertest.Panel
	t       *testing.T
	account *account
}

func newStand(t *testing.T, settings map[string]any) *stand {
	t.Helper()
	a := &account{products: map[int64]product{11: digital(11, 19900), 13: digital(13, 49900)}}
	p := providertest.New(t, providertest.Config{Manifest: manifestJSON, Settings: settings, Secrets: map[string]string{apiKey: key}, Provider: providertest.Handler(a)})
	t.Cleanup(func() {
		for _, secret := range []string{strconv.FormatInt(buyer, 10), "VPN", "@buyer"} {
			if strings.Contains(p.Journal(), secret) {
				t.Errorf("%q is in the journal", secret)
			}
		}
	})
	return &stand{p, t, a}
}

// outcome is a result or a failure in words.
func outcome(result json.RawMessage, err error) string {
	if err != nil {
		return err.Error()
	}
	return string(result)
}

// invoice opens the invoice of a payment and gives its external id.
func (s *stand) invoice(payment, tg, amount int64) string {
	s.t.Helper()
	result, err := s.Do(s.t.Context(), "payment.invoice", order(payment, tg, amount))
	if err != nil {
		s.t.Fatalf("the invoice %d: %v", payment, err)
	}
	var made struct {
		ExternalID string `json:"external_id"`
	}
	if err := json.Unmarshal(result, &made); err != nil {
		s.t.Fatal(err)
	}
	return made.ExternalID
}

func order(payment, tg, amount int64) map[string]any {
	return map[string]any{"payment_id": payment, "idempotency_key": fmt.Sprintf("mikan-%d", payment), "description": "VPN · a month", "tg_id": tg,
		"amount": map[string]any{"minor": amount, "currency": "RUB", "exp": 2}, "return_url": "https://t.me/mikan_bot", "webhook_url": ""}
}

func (s *stand) status(externalID string) string {
	return outcome(s.Do(s.t.Context(), "payment.status", map[string]any{"external_id": externalID}))
}

func inStatus(status string, amount int64) string {
	return fmt.Sprintf(`{"status":"%s","amount":{"minor":%d,"currency":"RUB","exp":2}}`, status, amount)
}

func paidBy(externalID string) string { return `{"external_id":"` + externalID + `"}` }

func notification(product, id, tg int64) []byte {
	return fmt.Appendf(nil, `{"name":"new_digital_product","payload":{"product_id":%d,"purchase_id":%d,"telegram_user_id":%d,"telegram_username":"@buyer"}}`, product, id, tg)
}

// notify delivers a notification with the signature given.
func (s *stand) notify(body []byte, signature string) string {
	return outcome(s.Notify(s.t.Context(), providertest.Notification{RemoteIP: "203.0.113.7", Header: http.Header{"Trbt-Signature": {signature}}, Body: body}))
}

// buy delivers the signed notification of a purchase.
func (s *stand) buy(product, id, tg int64) string {
	body := notification(product, id, tg)
	return s.notify(body, sign(body))
}

func sign(body []byte) string {
	mac := hmac.New(sha256.New, []byte(key))
	mac.Write(body)
	return hex.EncodeToString(mac.Sum(nil))
}

// want compares an outcome with what it is to be.
func (s *stand) want(what, got, want string) {
	s.t.Helper()
	if got != want {
		s.t.Errorf("%s: %s, want %s", what, got, want)
	}
}

// v1 answered with no currency about an open invoice whose price it did not know. The contract of v3
// takes no such answer, and the panel reads the amount of a paid invoice alone.
func withCurrency(t *testing.T, goldens []providertest.Golden) []providertest.Golden {
	t.Helper()
	for i := range goldens {
		var body map[string]any
		if err := json.Unmarshal(goldens[i].V1.Body, &body); err != nil {
			t.Fatal(err)
		}
		if body["status"] != "pending" || body["currency"] != "" {
			continue
		}
		body["currency"] = anyCurrency
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		goldens[i].V1.Body = raw
	}
	return goldens
}

func TestGoldens(t *testing.T) {
	for dir, run := range map[string]providertest.Run{"testdata/v1": run, "testdata/v1/after_warmup": runWarm} {
		files, err := filepath.Glob(filepath.Join(dir, "*.json"))
		if err != nil || len(files) == 0 {
			t.Fatalf("no goldens in %s (%v)", dir, err)
		}
		for _, file := range files {
			t.Run(strings.TrimSuffix(filepath.Base(file), ".json"), func(t *testing.T) {
				goldens, err := providertest.LoadGoldens(file)
				if err != nil {
					t.Fatal(err)
				}
				providertest.Play(t, manifestJSON, withCurrency(t, goldens), run)
			})
		}
	}
}

// The admin reads at which field the settings are refused, before they are saved.
func TestCheckNamesTheField(t *testing.T) {
	s := newStand(t, nil)
	s.Start(run)
	for _, c := range []struct{ name, products, key, want string }{
		{"the products of the account", "13, 11", key, `{"ok":true}`},
		{"a product of nobody", "11,99", key, `{"ok":false,"problems":[{"field":"products","code":"bad_settings","message":{` +
			`"en":"Product 99 is not an approved digital product of this Tribute account","ru":"Товар 99 — не одобренный цифровой товар этого аккаунта Tribute"}}]}`},
		{"a wrong key", "", newKey, `{"ok":false,"problems":[{"field":"api_key","code":"bad_credentials","message":{"en":"The provider refused the keys","ru":"Провайдер не принял ключи"}}]}`},
	} {
		s.want(c.name, outcome(s.Check(t.Context(), map[string]any{"products": c.products}, map[string]string{apiKey: c.key})), c.want)
	}
}

// Only what is proven to be forged is refused for good: Tribute sends the rest again. The panel hands
// over no notification without the key, so one that cannot be checked is an item in hand already.
func TestNotificationNobodyCanCheck(t *testing.T) {
	s := newStand(t, nil)
	s.Start(run)
	ext := s.invoice(4217, buyer, 19900)
	s.want("no body and no signature", s.notify(nil, ""), refused)
	s.want("the name of the key for a signature", s.notify(notification(11, 1, buyer), apiKey), refused)
	body := notification(11, 1, buyer)
	inHand := map[string]any{"remote_ip": "203.0.113.7", "headers": http.Header{"Trbt-Signature": {sign(body)}}, "secret_headers": map[string]string{}, "body_base64": body}
	s.Reenter(apiKey)
	s.want("a key to enter again", outcome(s.Do(t.Context(), "payment.webhook", inHand)), unavailable)
	s.Save(nil, nil)
	s.want("no key", outcome(s.Do(t.Context(), "payment.webhook", inHand)), unavailable)
	s.Save(nil, map[string]string{apiKey: key})
	s.want("the key entered again", s.buy(11, 1, buyer), paidBy(ext))
}

// An answer that is none leaves a paid invoice to be asked about again, and an open one pending: an error
// would keep the panel from asking about the others.
func TestProviderAnswersNonsense(t *testing.T) {
	for name, answer := range map[string]http.HandlerFunc{
		"a redirect": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Location", "https://evil.example/api")
			w.WriteHeader(http.StatusFound)
		},
		"over a mebibyte": func(w http.ResponseWriter, _ *http.Request) {
			_, _ = io.WriteString(w, `{"id":11,"amount":19900,"currency":"RUB","rows":[]}`+strings.Repeat(" ", 1<<20))
		},
		"a page":  func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "<html>Bad gateway</html>") },
		"silence": func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newStand(t, nil)
			s.Start(run)
			ext := s.invoice(4217, buyer, 19900)
			s.buy(11, 1, buyer)
			s.account.answer(answer)
			for _, c := range []struct {
				kind string
				body map[string]any
				want string
			}{
				{"payment.check", nil, unavailable},
				{"payment.invoice", order(4218, buyer, 19900), unavailable},
				{"payment.status", map[string]any{"external_id": ext}, unavailable},
				{"payment.status", map[string]any{"external_id": "11.7012345678.4219"}, inStatus("pending", 0)},
			} {
				ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
				s.want(c.kind, outcome(s.Do(ctx, c.kind, c.body)), c.want)
				cancel()
			}
		})
	}
}
