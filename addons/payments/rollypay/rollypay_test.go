package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	addon "github.com/Miroshka000/mikan/sdk/addon-go"

	"github.com/getmikan/marketplace/addons/internal/provider"
	"github.com/getmikan/marketplace/addons/internal/provider/providertest"
)

const (
	apiKey        = "rpk_example_key_of_the_terminal"
	signingSecret = "whsec_example_secret_of_the_terminal"
	description   = "A month for the buyer"
	// unavailable is a failure the panel comes back after.
	unavailable = "provider_unavailable (retry: true)"
	orderExists = "rollypay_order_exists (retry: false)"
	opened      = `{"external_id":"pay_2","pay_url":"https://pay.rollypay.io/pay/tok_2"}`
	live        = `{"payment_id":"pay_2","order_id":"mikan-4217","status":"created","pay_url":"https://pay.rollypay.io/pay/tok_2","amount":"199.00","payment_currency":"RUB"}`
	closed      = `{"payment_id":"pay_1","order_id":"mikan-4217","status":"expired","pay_url":"https://pay.rollypay.io/pay/tok_1","amount":"199.00","payment_currency":"RUB"}`
)

func run(ctx context.Context, opts ...addon.Option) error {
	return provider.Run(ctx, manifestJSON, build, opts...)
}

func start(t *testing.T, h http.HandlerFunc) *providertest.Panel {
	t.Helper()
	p := providertest.New(t, providertest.Config{Manifest: manifestJSON, Provider: providertest.Handler(h),
		Secrets: map[string]string{"api_key": apiKey, "signing_secret": signingSecret}})
	p.Start(run)
	return p
}

// outcome is a result or a failure in words.
func outcome(result json.RawMessage, err error) string {
	if err != nil {
		return err.Error()
	}
	return string(result)
}

func order() map[string]any {
	return map[string]any{"payment_id": 4217, "idempotency_key": "mikan-4217", "amount": map[string]any{"minor": 19900, "currency": "RUB", "exp": 2},
		"description": description, "return_url": "https://panel.example.com/tg", "webhook_url": ""}
}

// v1 took a payment somebody else is making or has made for an order the panel only now opens.
var notOurs = []string{"invoice_again_processing", "invoice_again_paid"}

func TestGoldens(t *testing.T) {
	files, err := filepath.Glob("testdata/v1/*.json")
	if err != nil || len(files) == 0 {
		t.Fatalf("no goldens (%v)", err)
	}
	for _, file := range files {
		name := strings.TrimSuffix(filepath.Base(file), ".json")
		t.Run(name, func(t *testing.T) {
			goldens, err := providertest.LoadGoldens(file)
			if err != nil {
				t.Fatal(err)
			}
			if slices.Contains(notOurs, name) {
				goldens[0].V1 = providertest.V1Answer{Status: http.StatusUnprocessableEntity, Body: json.RawMessage(`{"code":"rollypay_order_exists"}`)}
			}
			providertest.Play(t, manifestJSON, goldens, run)
		})
	}
}

// The payment of an order RollyPay already has is the invoice only when it can be the one of an attempt
// whose answer was lost: a panel set up anew counts its orders from one again, and to hand out what the
// old one sold would give the goods for another's money, or ask for another sum.
func TestOrderThatExists(t *testing.T) {
	for _, c := range []struct{ name, list, want string }{
		{"a bare list", "[" + closed + "," + live + "]", opened},
		{"beside other lists", `{"links":[{"rel":"next"}],"data":[` + live + `],"tags":["new"],"total":1}`, opened},
		{"closed, beside other lists", `{"links":[{"rel":"next"}],"data":[` + closed + `]}`, orderExists},
		{"of another order", "[" + strings.ReplaceAll(live, "4217", "4218") + "]", orderExists},
		{"paid by somebody", "[" + strings.Replace(live, "created", "paid", 1) + "]", orderExists},
		{"being paid by somebody", "[" + strings.Replace(live, "created", "processing", 1) + "]", orderExists},
		{"of another sum", "[" + strings.Replace(live, "199.00", "50.00", 1) + "]", orderExists},
		{"in another currency", "[" + strings.Replace(live, "RUB", "EUR", 1) + "]", orderExists},
		{"with the zeros of a long amount", "[" + strings.Replace(live, "199.00", "199.00000000", 1) + "]", opened},
	} {
		t.Run(c.name, func(t *testing.T) {
			p := start(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodPost {
					w.WriteHeader(http.StatusConflict)
					return
				}
				_, _ = io.WriteString(w, c.list)
			})
			for range 8 { // the lists of an object come in an order of their own each time
				if got := outcome(p.Do(t.Context(), "payment.invoice", order())); got != c.want {
					t.Fatalf("got %s, want %s", got, c.want)
				}
			}
		})
	}
}

// RollyPay takes a nonce once, and the look for an order is a request of its own.
func TestNonceIsNewForEachRequest(t *testing.T) {
	asked := make(chan string, 8)
	p := start(t, func(w http.ResponseWriter, r *http.Request) {
		asked <- r.Header.Get("X-Nonce")
		if r.Method == http.MethodPost {
			w.WriteHeader(http.StatusConflict)
			return
		}
		_, _ = io.WriteString(w, "["+live+"]")
	})
	const times = 2
	for range times {
		if got := outcome(p.Do(t.Context(), "payment.invoice", order())); got != opened {
			t.Fatalf("got %s, want %s", got, opened)
		}
	}
	close(asked)
	hex16 := regexp.MustCompile("^[0-9a-f]{32}$")
	seen := map[string]bool{}
	for nonce := range asked {
		if !hex16.MatchString(nonce) || seen[nonce] {
			t.Errorf("the nonce %q is malformed or used", nonce)
		}
		seen[nonce] = true
	}
	if len(seen) != 2*times {
		t.Errorf("%d nonces, want %d", len(seen), 2*times)
	}
}

// A notification the panel cannot check by the secret comes again: a refusal would be its last.
func TestNotificationWithoutASecret(t *testing.T) {
	p := start(t, nil)
	signed := providertest.Notification{RemoteIP: "203.0.113.7", Header: http.Header{"X-Signature": {strings.Repeat("ab", 32)}, "X-Timestamp": {"1767225600"}},
		Body: []byte(`{"event_type":"payment.paid","payment_id":"pay_2"}`)}
	p.Reenter("signing_secret")
	if got := outcome(p.HandOver(t.Context(), signed)); got != unavailable {
		t.Errorf("a secret to enter again: %s", got)
	}
	p.Save(nil, map[string]string{"api_key": apiKey})
	if got := outcome(p.HandOver(t.Context(), signed)); got != unavailable {
		t.Errorf("no secret: %s", got)
	}
}

func TestProviderAnswersNonsense(t *testing.T) {
	bodies := map[string]map[string]any{
		"payment.check":   nil,
		"payment.status":  {"external_id": "pay_2"},
		"payment.invoice": order(),
	}
	for name, answer := range map[string]http.HandlerFunc{
		"a redirect": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Location", "https://evil.example/api")
			w.WriteHeader(http.StatusFound)
		},
		"over a mebibyte": func(w http.ResponseWriter, _ *http.Request) {
			_, _ = io.WriteString(w, live+strings.Repeat(" ", 1<<20))
		},
		"a page":  func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "<html>Bad gateway</html>") },
		"silence": func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := start(t, answer)
			for kind, body := range bodies {
				ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
				if got := outcome(p.Do(ctx, kind, body)); got != unavailable {
					t.Errorf("%s: %s, want %s", kind, got, unavailable)
				}
				cancel()
			}
			if strings.Contains(p.Journal(), description) {
				t.Error("the description of the invoice is in the journal")
			}
		})
	}
}
