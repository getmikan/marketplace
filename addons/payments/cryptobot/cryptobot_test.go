package main

import (
	"context"
	"encoding/json"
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
	mainToken = "12345:AAexample_token_of_the_main_net"
	testToken = "67890:AAexample_token_of_the_testnet"

	description = "A month for the buyer"
	// unavailable is a failure the panel comes back after.
	unavailable = "provider_unavailable (retry: true)"
)

func run(ctx context.Context, opts ...addon.Option) error {
	return provider.Run(ctx, manifestJSON, build, opts...)
}

func start(t *testing.T, h http.HandlerFunc) *providertest.Panel {
	t.Helper()
	p := providertest.New(t, providertest.Config{Manifest: manifestJSON, Secrets: map[string]string{"token": mainToken}, Provider: providertest.Handler(h)})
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

func TestGoldens(t *testing.T) { providertest.Replay(t, manifestJSON, "testdata/v1", run) }

// The keys of the form are asked about on the network of the form, whatever is saved.
func TestDraftIsCheckedOnItsOwnNetwork(t *testing.T) {
	const refused = `{"ok":false,"problems":[{"field":"token","code":"bad_credentials","message":{"en":"The provider refused the keys","ru":"Провайдер не принял ключи"}}]}`
	p := start(t, func(w http.ResponseWriter, r *http.Request) {
		if want := map[string]string{"pay.crypt.bot": mainToken, "testnet-pay.crypt.bot": testToken}[r.URL.Host]; r.Header.Get("Crypto-Pay-API-Token") != want {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = io.WriteString(w, `{"ok":false,"error":{"code":401,"name":"UNAUTHORIZED"}}`)
			return
		}
		_, _ = io.WriteString(w, `{"ok":true,"result":{"app_id":1}}`)
	})
	for _, c := range []struct {
		name    string
		testnet bool
		token   string
		want    string
	}{
		{"the testnet with its token", true, testToken, `{"ok":true}`},
		{"the testnet with a token of the main net", true, mainToken, refused},
		{"the main net with a token of the testnet", false, testToken, refused},
	} {
		if got := outcome(p.Check(t.Context(), map[string]any{"testnet": c.testnet}, map[string]string{"token": c.token})); got != c.want {
			t.Errorf("%s: %s, want %s", c.name, got, c.want)
		}
	}
	if got := outcome(p.Do(t.Context(), "payment.check", nil)); got != `{"ok":true}` {
		t.Errorf("what is saved: %s", got)
	}
}

// An active invoice is the one of an earlier attempt when it is for the same order and the same money. A
// panel set up anew counts its orders from one again, and the buyer would pay what the old one asked for.
func TestInvoiceOpenedBefore(t *testing.T) {
	const (
		earlier = `{"external_id":"7","pay_url":"https://t.me/CryptoBot?start=IV7"}`
		made    = `{"external_id":"8","pay_url":"https://t.me/CryptoBot?start=IV8"}`
	)
	invoice := func(id, payload, amount, fiat string) string {
		return `{"invoice_id":` + id + `,"payload":"` + payload + `","amount":"` + amount + `","fiat":"` + fiat + `","bot_invoice_url":"https://t.me/CryptoBot?start=IV` + id + `"}`
	}
	for _, c := range []struct{ name, active, want string }{
		{"the same", invoice("7", "mikan-4217", "199.00", "RUB"), earlier},
		{"beside one whose amount is not read", invoice("6", "other", "", "RUB") + "," + invoice("7", "mikan-4217", "199.00", "RUB"), earlier},
		{"another order", invoice("7", "mikan-4218", "199.00", "RUB"), made},
		{"another sum", invoice("7", "mikan-4217", "50.00", "RUB"), made},
		{"another currency", invoice("7", "mikan-4217", "199.00", "USD"), made},
	} {
		t.Run(c.name, func(t *testing.T) {
			p := start(t, func(w http.ResponseWriter, r *http.Request) {
				result := invoice("8", "mikan-4217", "199.00", "RUB")
				if strings.HasSuffix(r.URL.Path, "/getInvoices") {
					result = `{"items":[` + c.active + `]}`
				}
				_, _ = io.WriteString(w, `{"ok":true,"result":`+result+`}`)
			})
			if got := outcome(p.Do(t.Context(), "payment.invoice", order())); got != c.want {
				t.Errorf("got %s, want %s", got, c.want)
			}
		})
	}
}

// A notification the panel cannot check by the token comes again: a refusal would be its last.
func TestNotificationWithoutAToken(t *testing.T) {
	p := start(t, nil)
	signed := providertest.Notification{RemoteIP: "203.0.113.7", Header: http.Header{"Crypto-Pay-Api-Signature": {strings.Repeat("ab", 32)}},
		Body: []byte(`{"update_type":"invoice_paid","payload":{"invoice_id":7}}`)}
	p.Reenter("token")
	if got := outcome(p.HandOver(t.Context(), signed)); got != unavailable {
		t.Errorf("a token to enter again: %s", got)
	}
	p.Save(nil, nil)
	if got := outcome(p.HandOver(t.Context(), signed)); got != unavailable {
		t.Errorf("no token: %s", got)
	}
}

func TestProviderAnswersNonsense(t *testing.T) {
	bodies := map[string]map[string]any{
		"payment.check":   nil,
		"payment.status":  {"external_id": "7"},
		"payment.invoice": order(),
	}
	for name, answer := range map[string]http.HandlerFunc{
		"a redirect": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Location", "https://evil.example/api")
			w.WriteHeader(http.StatusFound)
		},
		"over a mebibyte": func(w http.ResponseWriter, _ *http.Request) {
			_, _ = io.WriteString(w, `{"ok":true,"result":{}}`+strings.Repeat(" ", 1<<20))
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
