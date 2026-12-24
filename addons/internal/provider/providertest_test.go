package provider_test

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"

	addon "github.com/Miroshka000/mikan/sdk/addon-go"

	"github.com/getmikan/marketplace/addons/internal/provider"
	"github.com/getmikan/marketplace/addons/internal/provider/providertest"
)

const (
	savedKey = "example_key_saved_1"
	newKey   = "example_key_entered_2"
)

// exampleShop is an adapter as the real ones are, small: its provider has one invoice.
type exampleShop struct{}

func (exampleShop) ask(ctx context.Context, c *provider.Call, method, path string, body []byte) error {
	resp, err := c.Fetch(ctx, provider.Request{Method: method, URL: "https://api.example.com" + path, Body: body, Secrets: []string{"key"},
		Header: map[string]string{"Content-Type": "application/json", "X-Shop": c.Settings.String("shop")}})
	switch {
	case err != nil:
		return err
	case resp.Status == http.StatusUnauthorized:
		return provider.BadCredentials("HTTP 401").At("key", nil)
	case resp.Status != http.StatusOK:
		return provider.ProviderUnavailable(fmt.Sprintf("HTTP %d", resp.Status))
	}
	return nil
}

func (s exampleShop) Check(ctx context.Context, c *provider.Call) error {
	return s.ask(ctx, c, http.MethodGet, "/me", nil)
}

func (s exampleShop) CreateInvoice(ctx context.Context, c *provider.Call, r provider.InvoiceRequest) (provider.Invoice, error) {
	err := s.ask(ctx, c, http.MethodPost, "/invoices", []byte(`{"sum":"`+provider.FormatMinor(r.Amount.Minor)+`"}`))
	return provider.Invoice{ExternalID: "ext-1", PayURL: "https://pay.example.com/1"}, err
}

func (s exampleShop) Status(ctx context.Context, c *provider.Call, id string) (provider.Status, error) {
	return provider.Status{Status: provider.StatusPaid, Amount: rubles}, s.ask(ctx, c, http.MethodGet, "/invoices/"+id, nil)
}

func (exampleShop) Webhook(ctx context.Context, c *provider.Call, n provider.Notification) (string, error) {
	if n.SecretHeader("X-Callback-Key") == "key" {
		return "ext-1", nil
	}
	valid, err := c.Verify(ctx, "key", provider.HMACSHA256KeySHA256, n.Header.Get("X-Signature"), n.Body)
	if err != nil {
		return "", err
	}
	if !valid {
		return "", provider.BadRequest("the signature does not match the key")
	}
	return "ext-1", nil
}

func (s exampleShop) Refund(ctx context.Context, c *provider.Call, id string, _ provider.Money) error {
	return s.ask(ctx, c, http.MethodPost, "/invoices/"+id+"/refund", nil)
}

func runExample(ctx context.Context, opts ...addon.Option) error {
	return provider.Run(ctx, []byte(manifestJSON), func(provider.Deps) provider.Provider { return exampleShop{} }, opts...)
}

// newExample is providertest with the adapter on it. Its provider takes the keys of keys and
// says the key it got back, which the panel has to cut out.
func newExample(t *testing.T, keys ...string) *providertest.Panel {
	t.Helper()
	p := providertest.New(t, providertest.Config{Manifest: []byte(manifestJSON), Settings: map[string]any{"shop": "500100"}, Secrets: map[string]string{"key": savedKey},
		Provider: providertest.Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			given := r.Header.Get("Authorization")
			for _, key := range keys {
				if given == "Bearer "+key {
					_, _ = io.WriteString(w, given)
					return
				}
			}
			w.WriteHeader(http.StatusUnauthorized)
		}))})
	p.Start(runExample)
	return p
}

// outcome is a result, or the code of a failure as the panel has it.
func outcome(result json.RawMessage, err error) string {
	var failed *providertest.Failure
	if errors.As(err, &failed) {
		return fmt.Sprintf("%s retry=%t", failed.Code, failed.Retry)
	}
	if err != nil {
		return err.Error()
	}
	return string(result)
}

// The library goes through every kind on the panel of the adapters' tests, which holds it to the
// contract: the forms of the items and the results, the limits, and no key anywhere.
func TestOnTheStandInPanel(t *testing.T) {
	p := newExample(t, savedKey)
	var invoice map[string]any
	if err := json.Unmarshal([]byte(invoiceItem), &invoice); err != nil {
		t.Fatal(err)
	}
	about := map[string]any{"external_id": "ext-1"}
	refund := map[string]any{"external_id": "ext-1", "amount": invoice["amount"], "idempotency_key": "mikan-refund-1"}
	for _, c := range []struct {
		kind string
		body map[string]any
		want string
	}{
		{"payment.check", nil, `{"ok":true}`},
		{"payment.invoice", invoice, `{"external_id":"ext-1","pay_url":"https://pay.example.com/1"}`},
		{"payment.status", about, `{"status":"paid","amount":{"minor":19900,"currency":"RUB","exp":2}}`},
		{"payment.refund", refund, `{}`},
	} {
		if got := outcome(p.Do(t.Context(), c.kind, c.body)); got != c.want {
			t.Errorf("%s: %s, want %s", c.kind, got, c.want)
		}
	}
	var asked sync.WaitGroup
	for range 16 {
		asked.Go(func() {
			if _, err := p.Do(t.Context(), "payment.status", about); err != nil {
				t.Errorf("one of 16 at a time: %v", err)
			}
		})
	}
	asked.Wait()
	for _, call := range p.Calls() {
		if call.Status == http.StatusTooManyRequests || call.Path == "net/fetch" && call.Item == "" {
			t.Errorf("a request the panel is not to get: %+v", call)
		}
	}
	p.Reenter("key")
	if got := outcome(p.Do(t.Context(), "payment.status", about)); got != "provider_unavailable retry=true" {
		t.Errorf("with a key to enter again: %s", got)
	}
}

// The keys of the form are asked about before they are saved, and those saved stay in use.
func TestDraftOnTheStandInPanel(t *testing.T) {
	const refused = `{"ok":false,"problems":[{"field":"key","code":"bad_credentials","message":{"en":"The provider refused the keys","ru":"Провайдер не принял ключи"}}]}`
	p := newExample(t, newKey)
	form := map[string]any{"shop": "7"}
	if got := outcome(p.Check(t.Context(), form, map[string]string{"key": newKey})); got != `{"ok":true}` {
		t.Errorf("the new key: %s", got)
	}
	if got := outcome(p.Check(t.Context(), form, map[string]string{"key": "example_key_wrong_3"})); got != refused {
		t.Errorf("a wrong one: %s", got)
	}
	if got := outcome(p.Do(t.Context(), "payment.check", nil)); got != refused {
		t.Errorf("the saved one: %s", got)
	}
}

func TestNotificationsOnTheStandInPanel(t *testing.T) {
	p := newExample(t, savedKey)
	body := []byte("\xff\x00{}")
	sign := func(key string) string {
		sum := sha256.Sum256([]byte(key))
		mac := hmac.New(sha256.New, sum[:])
		mac.Write(body)
		return hex.EncodeToString(mac.Sum(nil))
	}
	const genuine, forged = `{"external_id":"ext-1"}`, "bad_request retry=false"
	for _, c := range []struct{ name, header, value, want string }{
		{"by the key", "X-Signature", sign(savedKey), genuine},
		{"in capitals", "X-Signature", strings.ToUpper(sign(savedKey)), genuine},
		{"by another key", "X-Signature", sign(newKey), forged},
		{"with none", "X-Other", "1", forged},
		{"with the key in a header", "X-Callback-Key", savedKey, genuine},
		{"with the name of the key in it", "X-Callback-Key", "key", forged},
	} {
		n := providertest.Notification{RemoteIP: "203.0.113.7", Header: http.Header{c.header: {c.value}}, Body: body}
		if got := outcome(p.Notify(t.Context(), n)); got != c.want {
			t.Errorf("a notification signed %s: %s, want %s", c.name, got, c.want)
		}
	}
}
