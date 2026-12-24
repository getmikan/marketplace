package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	addon "github.com/Miroshka000/mikan/sdk/addon-go"

	"github.com/getmikan/marketplace/addons/internal/provider"
	"github.com/getmikan/marketplace/addons/internal/provider/providertest"
)

const (
	merchantID    = "1a021d91-9b26-4762-b303-5d4aac74e921"
	secretKey     = "example-platega-key"
	transactionID = "3fa85f64-5717-4562-b3fc-2c963f66afa6"
	description   = "VPN · Месяц"
	returnURL     = "https://panel.example.com/tg"

	refused     = "bad_request retry=false"
	unavailable = "provider_unavailable retry=true"
)

func run(ctx context.Context, opts ...addon.Option) error {
	return provider.Run(ctx, manifestJSON, build, opts...)
}

// The adapter asks Platega for the same as its v1 did, byte for byte, and makes the same of the answers.
// But for a confirmed transaction with a fraction of a kopeck in it, which v1 never saw paid.
func TestGoldens(t *testing.T) {
	providertest.ReplayBut(t, manifestJSON, "testdata/v1", run, map[string]providertest.V1Answer{
		"status_fraction_of_kopeck": {Status: http.StatusOK, Body: json.RawMessage(`{"status":"paid","amount":17745,"currency":"RUB"}`)}})
}

// The fee of 5% on a price with kopecks ends in a fraction of one. The panel wants the price covered, so
// what is dropped can only be to the shop's favor.
func TestParseAmount(t *testing.T) {
	for _, c := range []struct {
		amount string
		minor  int64
		ok     bool
	}{
		{"177.6075000000000000", 17760, true},
		{"198.9999999999999999", 19899, true},
		{"10.5000000000000000", 1050, true},
		{"199", 19900, true},
		{"1.9900e2", 0, false},
		{"-1.0000", 0, false},
		{"", 0, false},
	} {
		if minor, ok := parseAmount(c.amount); minor != c.minor || ok != c.ok {
			t.Errorf("%q is %d %t, want %d %t", c.amount, minor, ok, c.minor, c.ok)
		}
	}
}

// newPanel is a panel with the adapter on it and answers for Platega.
func newPanel(t *testing.T, answers http.HandlerFunc) *providertest.Panel {
	t.Helper()
	p := providertest.New(t, providertest.Config{Manifest: manifestJSON, Settings: map[string]any{"merchant_id": merchantID},
		Secrets: map[string]string{"secret": secretKey}, Provider: providertest.Handler(answers)})
	p.Start(run)
	return p
}

func newTransaction() map[string]any {
	return map[string]any{"payment_id": 4217, "idempotency_key": "mikan-4217", "description": description, "return_url": returnURL,
		"amount": map[string]any{"minor": 19900, "currency": "RUB", "exp": 2}, "webhook_url": "https://panel.example.com/pay/addon/platega/tok"}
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

// A callback is proven by the panel, which knows the key: the adapter takes its word in secret_headers and
// nothing the sender can write, and holds the merchant to the settings itself.
func TestCallbackCredentials(t *testing.T) {
	const confirmed = `{"id":"` + transactionID + `","status":"CONFIRMED"}`
	type headers map[string][]string
	type held map[string]string
	p := newPanel(t, http.NotFound)
	callback := func(h headers, s held, body string) string {
		return outcome(p.Do(t.Context(), "payment.webhook", map[string]any{"remote_ip": "203.0.113.5", "headers": h, "secret_headers": s, "body_base64": []byte(body)}))
	}
	merchant := headers{"X-Merchantid": {merchantID}}
	for _, c := range []struct {
		name    string
		headers headers
		held    held
		body    string
		want    string
	}{
		{"Platega's own", merchant, held{"X-Secret": "secret"}, confirmed, `{"external_id":"` + transactionID + `"}`},
		{"a wrong key", headers{"X-Merchantid": {merchantID}, "X-Secret": {"guess"}}, held{}, confirmed, refused},
		{"the name of the key for the key", headers{"X-Merchantid": {merchantID}, "X-Secret": {"secret"}}, held{}, confirmed, refused},
		{"the key in another header", merchant, held{"X-Other": "secret"}, confirmed, refused},
		{"no key", merchant, held{}, confirmed, refused},
		{"another merchant", headers{"X-Merchantid": {transactionID}}, held{"X-Secret": "secret"}, confirmed, refused},
		{"no merchant", headers{}, held{"X-Secret": "secret"}, confirmed, refused},
		{"nothing in it", merchant, held{"X-Secret": "secret"}, "", refused},
	} {
		if got := callback(c.headers, c.held, c.body); got != c.want {
			t.Errorf("%s: %s, want %s", c.name, got, c.want)
		}
	}
	p.Save(nil, map[string]string{"secret": secretKey})
	if got := callback(headers{}, held{"X-Secret": "secret"}, confirmed); got != refused {
		t.Errorf("no merchant in the settings nor in the callback: %s", got)
	}
}

// What is no answer of Platega's is no refusal: the method is asked again later.
func TestNoAnswer(t *testing.T) {
	const good = `{"transactionId":"` + transactionID + `","url":"https://pay.platega.io/?id=1","status":"CONFIRMED","paymentDetails":{"amount":199,"currency":"RUB"}}`
	for name, answers := range map[string]http.HandlerFunc{
		"a redirect": func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "https://elsewhere.example.com/", http.StatusFound)
		},
		"over a mebibyte": func(w http.ResponseWriter, _ *http.Request) {
			_, _ = io.WriteString(w, strings.Repeat(" ", 1<<20+1-len(good))+good)
		},
		"a page":  func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "<html>Just a moment</html>") },
		"silence": func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := newPanel(t, answers)
			for kind, body := range map[string]map[string]any{"check": nil, "invoice": newTransaction(), "status": {"external_id": transactionID}} {
				ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
				if got := outcome(p.Do(ctx, "payment."+kind, body)); got != unavailable {
					t.Errorf("%s: %s", kind, got)
				}
				cancel()
			}
		})
	}
}

// The admin reads the journal: nothing of the buyer or the form goes there. The panel of the tests looks
// for the key itself.
func TestJournal(t *testing.T) {
	p := newPanel(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, `{"message":"`+description+`"}`)
	})
	if got := outcome(p.Do(t.Context(), "payment.invoice", newTransaction())); got != "platega_http_400 retry=false" {
		t.Errorf("a refused transaction: %s", got)
	}
	forged := providertest.Notification{RemoteIP: "203.0.113.5", Header: http.Header{"X-Merchantid": {merchantID}}, Body: []byte(`{"id":"1"}`)}
	if got := outcome(p.Notify(t.Context(), forged)); got != refused {
		t.Errorf("a forged callback: %s", got)
	}
	journal := p.Journal()
	if !strings.Contains(journal, "platega_http_400") {
		t.Errorf("the journal does not tell of the refusal:\n%s", journal)
	}
	for _, private := range []string{description, merchantID, returnURL, "199.00"} {
		if strings.Contains(journal, private) {
			t.Errorf("the journal has %q:\n%s", private, journal)
		}
	}
}

// Platega does not say which of the two it refused: the admin reads so at the key.
func TestCheckNamesTheField(t *testing.T) {
	p := newPanel(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Merchantid") == merchantID && r.Header.Get("X-Secret") == secretKey {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.WriteHeader(http.StatusUnauthorized)
	})
	// Both halves are those of the form that is about to be saved.
	for _, c := range []struct{ merchant, key, want string }{
		{merchantID, secretKey, `{"ok":true}`},
		{transactionID, secretKey, `"field":"secret","code":"bad_credentials"`},
		{merchantID, "another-platega-key", `"field":"secret","code":"bad_credentials"`},
	} {
		got := outcome(p.Check(t.Context(), map[string]any{"merchant_id": c.merchant}, map[string]string{"secret": c.key}))
		if !strings.Contains(got, c.want) || strings.Contains(got, "bad_credentials") && !strings.Contains(got, "merchant ID or the secret key") {
			t.Errorf("%s: %s, want %s", c.merchant, got, c.want)
		}
	}
}
