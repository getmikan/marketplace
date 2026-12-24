package providertest

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	addon "github.com/Miroshka000/mikan/sdk/addon-go"
)

// TestLiveRun plays a live run against a provider of the test's own.
func TestLiveRun(t *testing.T) {
	cases := map[string]struct {
		key, page, status string
		host, says        string
	}{
		"a new invoice":    {key: shopKey, page: "https://yoomoney.ru/pay/77", status: "pending", host: "yoomoney.ru"},
		"a wrong key":      {key: otherKey, says: "secret_key: bad_credentials"},
		"a foreign page":   {key: shopKey, page: "https://pay.elsewhere.example/77", status: "pending", says: "pay.elsewhere.example, which is not in checkout_hosts"},
		"a paid beginning": {key: shopKey, page: "https://yoomoney.ru/pay/77", status: "paid", says: "want it pending"},
	}
	for name, c := range cases {
		setup := liveSetup{Settings: map[string]any{"shop_id": "500100"}, Secrets: map[string]string{"secret_key": c.key},
			Invoice: map[string]any{"amount": map[string]any{"minor": 500, "exp": 2, "currency": "RUB"}}}
		p := setup.panel(t, manifestOf(t, "yookassa"), Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if _, key, _ := r.BasicAuth(); key != shopKey {
				w.WriteHeader(http.StatusUnauthorized)
			}
		})))
		p.Start(adapterOf(func(ctx *addon.Ctx, it *addon.Item) (any, error) {
			switch it.Kind {
			case kindCheck:
				req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "https://api.yookassa.ru/v3/me", nil)
				resp, err := ctx.Secrets.Fetch(req, "secret_key")
				if err == nil && resp.StatusCode == http.StatusUnauthorized {
					return json.RawMessage(`{"ok": false, "problems": [{"field": "secret_key", "code": "bad_credentials"}]}`), nil
				}
				return map[string]bool{"ok": true}, err
			case kindInvoice:
				return map[string]string{"external_id": "77", "pay_url": c.page}, nil
			}
			return map[string]any{"status": c.status, "amount": money{500, "RUB", moneyExp}}, nil
		}))
		host, err := setup.play(t.Context(), p)
		switch {
		case c.says == "" && (err != nil || host != c.host):
			t.Errorf("%s: %q, %v", name, host, err)
		case c.says != "" && (err == nil || !strings.Contains(err.Error(), c.says) || strings.Contains(err.Error(), "77")):
			t.Errorf("%s: got %v, want %q in it and no address", name, err, c.says)
		}
	}
}

// TestLiveFile: a file that is not read is told of without what is in it.
func TestLiveFile(t *testing.T) {
	for content, ok := range map[string]bool{
		"\ufeff" + `{"settings": {"testnet": true}, "secrets": {"token": "` + shopKey + `"}}`: true,
		`{"secrets": {"token": ` + shopKey + `}}`:                                             false,
		`{"` + shopKey + `": 1}`:                                                              false,
	} {
		file := filepath.Join(t.TempDir(), "live.json")
		if err := os.WriteFile(file, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		_, err := readLiveSetup(file)
		if (err == nil) != ok || err != nil && strings.Contains(err.Error(), shopKey) {
			t.Errorf("%s: %v", content, err)
		}
	}
}
