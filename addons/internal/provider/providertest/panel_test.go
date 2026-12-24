package providertest

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	addon "github.com/Miroshka000/mikan/sdk/addon-go"
	"github.com/Miroshka000/mikan/sdk/addon-go/api"
)

const (
	shopKey  = "live_example_key_000"
	otherKey = "live_example_key_111"
)

func manifestOf(t testing.TB, id string) []byte {
	t.Helper()
	raw, err := os.ReadFile("testdata/manifests/" + id + ".json")
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// adapterOf runs one handler for every kind of the lane.
func adapterOf(h func(*addon.Ctx, *addon.Item) (any, error)) Run {
	return func(ctx context.Context, opts ...addon.Option) error {
		app := addon.New(opts...)
		for _, kind := range []string{kindCheck, kindInvoice, kindStatus, kindWebhook, kindRefund} {
			app.Handle(kind, h)
		}
		return app.Run(ctx)
	}
}

// yookassa is an installation with a shop and its key; provider nil answers everything with 200.
func yookassa(t testing.TB, provider http.HandlerFunc) *Panel {
	if provider == nil {
		provider = func(http.ResponseWriter, *http.Request) {}
	}
	return New(t, Config{Manifest: manifestOf(t, "yookassa"), Settings: map[string]any{"shop_id": "500100"},
		Secrets: map[string]string{"secret_key": shopKey}, Provider: Handler(provider)})
}

// failureOf is err as the panel's word, which it has to be.
func failureOf(t testing.TB, err error) *Failure {
	t.Helper()
	var f *Failure
	if !errors.As(err, &f) {
		t.Fatalf("got %v, want a failure of the item", err)
	}
	return f
}

// TestStatusThroughThePanel: an item reaches the adapter, its request the provider with the key put in,
// and neither the answer of the provider nor the result has the key.
func TestStatusThroughThePanel(t *testing.T) {
	p := yookassa(t, func(w http.ResponseWriter, r *http.Request) {
		user, key, _ := r.BasicAuth()
		if r.URL.String() != "https://api.yookassa.ru/v3/payments/42" || user != "500100" || key != shopKey {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("X-Echo", r.Header.Get("Authorization"))
		_, _ = fmt.Fprintf(w, "you are %s, %s", key, r.Header.Get("Authorization"))
	})
	p.Start(adapterOf(func(c *addon.Ctx, it *addon.Item) (any, error) {
		req, err := http.NewRequestWithContext(c, http.MethodGet, "https://api.yookassa.ru/v3/payments/42", nil)
		if err != nil {
			return nil, err
		}
		resp, err := c.Secrets.Fetch(req, "secret_key")
		if err != nil {
			return nil, err
		}
		body, err := io.ReadAll(resp.Body)
		if err != nil || resp.StatusCode != http.StatusOK || string(body) != "you are ***, Basic ***" || resp.Header.Get("X-Echo") != "Basic ***" {
			return nil, addon.Fail("wrong_answer", false, fmt.Errorf("%d %s %v", resp.StatusCode, body, err))
		}
		return map[string]any{"status": "paid", "amount": map[string]any{"minor": 19900, "currency": "RUB", "exp": 2}}, nil
	}))
	result, err := p.Do(t.Context(), kindStatus, map[string]any{"external_id": "42"})
	if err != nil || !strings.Contains(string(result), `"paid"`) {
		t.Fatalf("got %s, %v", result, err)
	}
	calls := p.Calls()
	if last := calls[len(calls)-1]; last.Path != "net/fetch" || !strings.HasPrefix(last.Item, "pay_status_") || last.Status != http.StatusOK {
		t.Errorf("the last call is %+v", last)
	}
}

// TestDraft: payment.check has the values not saved yet, and no other item has them.
func TestDraft(t *testing.T) {
	p := yookassa(t, func(w http.ResponseWriter, r *http.Request) {
		user, key, _ := r.BasicAuth()
		if (user == "777") != (key == otherKey) {
			w.WriteHeader(http.StatusTeapot)
		}
	})
	p.Start(adapterOf(func(c *addon.Ctx, it *addon.Item) (any, error) {
		req, _ := http.NewRequestWithContext(c, http.MethodGet, "https://api.yookassa.ru/v3/me", nil)
		resp, err := c.Secrets.Fetch(req, "secret_key")
		if err != nil {
			return nil, err
		}
		if it.Kind == kindCheck {
			return map[string]any{"ok": resp.StatusCode == http.StatusOK && strings.Contains(string(it.Body), `"777"`)}, nil
		}
		return struct{}{}, nil
	}))
	result, err := p.Check(t.Context(), map[string]any{"shop_id": "777"}, map[string]string{"secret_key": otherKey})
	if err != nil || string(result) != `{"ok":true}` {
		t.Errorf("the check of the draft gives %s, %v", result, err)
	}
	if _, err := p.Do(t.Context(), kindRefund, map[string]any{"external_id": "42",
		"amount": money{100, "RUB", moneyExp}, "idempotency_key": "mikan-refund-1"}); err != nil {
		t.Errorf("a refund after it: %v", err)
	}
}

// TestFetchRefusals: the codes of errors.yaml, as an adapter gets them.
func TestFetchRefusals(t *testing.T) {
	big := strings.Repeat("a", fetchAnswerMax+1)
	p := New(t, Config{Manifest: manifestOf(t, "rollypay"), Secrets: map[string]string{"api_key": shopKey, "signing_secret": "whsec_example_00"},
		Provider: Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/moved":
				http.Redirect(w, r, "https://elsewhere.example/", http.StatusFound)
			case "/big":
				_, _ = io.WriteString(w, big)
			case "/silent":
				<-r.Context().Done()
			}
		}))})
	cases := map[string]struct {
		url, method string
		header      http.Header
		secrets     []string
		code, value string // "" of an answer, and its status in value
		misformed   bool   // 422, whatever the code
	}{
		"foreign host":          {url: "https://elsewhere.example/", code: "egress_denied", value: "host"},
		"host under an allowed": {url: "https://a.rollypay.io/", code: "egress_denied", value: "host"},
		"port":                  {url: "https://rollypay.io:8443/", code: "egress_denied", value: "port"},
		"http":                  {url: "http://rollypay.io/", code: "egress_denied", value: "scheme"},
		"secret without hosts":  {url: "https://rollypay.io/", secrets: []string{"signing_secret"}, code: "secret_host_denied", value: "signing_secret"},
		"unknown secret":        {url: "https://rollypay.io/", secrets: []string{"nothing"}, code: "secret_unknown", value: "nothing"},
		"header of the secret":  {url: "https://rollypay.io/", header: http.Header{"X-Api-Key": {"mine"}}, secrets: []string{"api_key"}, code: "inject_invalid", value: "/headers/X-API-Key"},
		"header of the panel":   {url: "https://rollypay.io/", header: http.Header{"Proxy-To": {"x"}}, code: "inject_invalid", value: "/headers/Proxy-To"},
		"redirect":              {url: "https://rollypay.io/moved", secrets: []string{"api_key"}, value: "302"},
		"over a mebibyte":       {url: "https://rollypay.io/big", code: "fetch_failed", value: "too_large"},
		"silence":               {url: "https://rollypay.io/silent", code: "fetch_timeout"},
		"no name of a header":   {url: "https://rollypay.io/", header: http.Header{"X Y": {"x"}}, method: http.MethodPost, misformed: true},
		"method":                {url: "https://rollypay.io/", method: http.MethodOptions, misformed: true},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			stop := p.Start(adapterOf(func(ctx *addon.Ctx, _ *addon.Item) (any, error) {
				of, cancel := context.WithTimeout(ctx, time.Second)
				defer cancel()
				req, err := http.NewRequestWithContext(of, c.method, c.url, nil)
				if err != nil {
					return nil, err
				}
				req.Header = c.header
				resp, err := ctx.Secrets.Fetch(req, c.secrets...)
				var refused *api.Error
				got := struct{ code, value string }{}
				if errors.As(err, &refused) {
					got.code = refused.Code
					if len(refused.Errors) > 0 && refused.Errors[0].Value != nil {
						got.value = fmt.Sprint(refused.Errors[0].Value)
					}
				} else if err == nil {
					got.value = fmt.Sprint(resp.StatusCode)
				}
				if c.misformed {
					if refused == nil || refused.Status != http.StatusUnprocessableEntity {
						t.Errorf("got %v, want a 422", err)
					}
				} else if got.code != c.code || got.value != c.value {
					t.Errorf("got %+v (%v), want %s %s", got, err, c.code, c.value)
				}
				return struct{}{}, nil
			}))
			defer stop()
			if _, err := p.Do(t.Context(), kindWebhook, map[string]any{"remote_ip": "203.0.113.7", "headers": map[string]any{},
				"secret_headers": map[string]any{}, "body_base64": ""}); err != nil {
				t.Error(err)
			}
		})
	}
}
