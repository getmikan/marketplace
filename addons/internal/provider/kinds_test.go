package provider_test

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/getmikan/marketplace/addons/internal/provider"
)

const (
	invoiceItem = `{"settings": {"shop": "500100", "test": true}, "secrets": ["key"], "payment_id": 88123, "idempotency_key": "mikan-88123",
		"amount": {"minor": 19900, "currency": "RUB", "exp": 2}, "description": "Подписка", "return_url": "https://t.me/mikan_bot",
		"webhook_url": "https://panel.example.com/s/pay/addon/example/tok", "receipt_email": "buyer@example.com", "browser_checkout": true}`
	statusItem = `{"settings": {"shop": "500100"}, "secrets": ["key"], "external_id": "ext-1"}`
	refundItem = `{"settings": {}, "secrets": ["key"], "external_id": "ext-1", "amount": {"minor": 19900, "currency": "RUB", "exp": 2}, "idempotency_key": "mikan-refund-1"}`
	// The panel writes the names of headers as net/http does.
	webhookItem = `{"settings": {}, "secrets": ["key"], "remote_ip": "203.0.113.7", "headers": {"X-Merchantid": ["500100"], "X-Many": ["a", "b"]},
		"secret_headers": {"X-Secret": "key"}, "body_base64": "/wD+e30="}`
)

// What each kind brings reaches the adapter, and what the adapter gives is the result of the contract.
func TestKinds(t *testing.T) {
	var got provider.InvoiceRequest
	var settings provider.Settings
	s := &shop{
		invoice: func(_ context.Context, c *provider.Call, r provider.InvoiceRequest) (provider.Invoice, error) {
			got, settings = r, c.Settings
			return provider.Invoice{ExternalID: "ext-1", PayURL: "https://pay.example.com/1?a=1&b=2"}, nil
		},
		status: func(_ context.Context, _ *provider.Call, id string) (provider.Status, error) {
			return provider.Status{Status: provider.StatusPaid, Amount: rubles}, wanted(id == "ext-1")
		},
		webhook: func(_ context.Context, _ *provider.Call, n provider.Notification) (string, error) {
			return "ext-1", wanted(n.RemoteIP == "203.0.113.7" && n.Header.Get("X-MerchantId") == "500100" && len(n.Header.Values("X-Many")) == 2 &&
				string(n.Body) == "\xff\x00\xfe{}" && n.SecretHeader("x-secret") == "key" && n.SecretHeader("X-Many") == "")
		},
		refund: func(_ context.Context, _ *provider.Call, id string, amount provider.Money) error {
			return wanted(id == "ext-1" && amount == rubles)
		},
	}
	p, _ := start(t, s)
	for _, c := range []struct{ kind, body, want string }{
		{"check", `{"settings": {"shop": "1"}, "secrets": []}`, `{"ok":true}`},
		{"invoice", invoiceItem, `{"external_id":"ext-1","pay_url":"https://pay.example.com/1?a=1\u0026b=2"}`},
		{"status", statusItem, `{"status":"paid","amount":{"minor":19900,"currency":"RUB","exp":2}}`},
		{"webhook", webhookItem, `{"external_id":"ext-1"}`},
		{"refund", refundItem, `{}`},
	} {
		if a := p.do(c.kind, c.body).String(); a != c.want {
			t.Errorf("payment.%s: %s, want %s", c.kind, a, c.want)
		}
	}
	want := provider.InvoiceRequest{PaymentID: 88123, IdempotencyKey: "mikan-88123", Amount: rubles, Description: "Подписка", ReturnURL: "https://t.me/mikan_bot",
		WebhookURL: "https://panel.example.com/s/pay/addon/example/tok", ReceiptEmail: "buyer@example.com", BrowserCheckout: true}
	if got != want || !reflect.DeepEqual(settings, provider.Settings{"shop": "500100", "test": true}) || settings.String("shop") != "500100" || !settings.Bool("test") {
		t.Errorf("the invoice asked for is %+v with %v", got, settings)
	}
	if text := p.journal.String(); !strings.Contains(text, "external_id=ext-1") {
		t.Errorf("the journal does not name the invoice:\n%s", text)
	}
	wantNothingOfTheBuyer(t, p)
}

func wanted(as bool) error {
	if as {
		return nil
	}
	return errors.New("it came otherwise")
}

func wantNothingOfTheBuyer(t *testing.T, p *panel) {
	t.Helper()
	for _, text := range []string{"500100", "Подписка", "buyer@example.com", "777000"} {
		if strings.Contains(p.journal.String(), text) {
			t.Errorf("%s is in the journal:\n%s", text, p.journal.String())
		}
	}
}

// An item that is not of its form does not reach the adapter.
func TestItemsAreChecked(t *testing.T) {
	reached := func() { t.Error("the adapter got the item") }
	s := &shop{
		invoice: func(context.Context, *provider.Call, provider.InvoiceRequest) (provider.Invoice, error) {
			reached()
			return provider.Invoice{}, nil
		},
		status: func(context.Context, *provider.Call, string) (provider.Status, error) {
			reached()
			return provider.Status{}, nil
		},
		refund: func(context.Context, *provider.Call, string, provider.Money) error { reached(); return nil },
	}
	p, _ := start(t, s)
	for _, c := range []struct{ kind, body, was, is string }{
		{"invoice", invoiceItem, `88123,`, `0,`},
		{"invoice", invoiceItem, `"payment_id": 88123`, `"payment_id": "88123"`},
		{"invoice", invoiceItem, `"mikan-88123"`, `""`},
		{"invoice", invoiceItem, `"mikan-88123"`, `"` + strings.Repeat("k", 65) + `"`},
		{"invoice", invoiceItem, `"minor": 19900`, `"minor": 0`},
		{"invoice", invoiceItem, `"RUB"`, `"USD"`},
		{"invoice", invoiceItem, `"exp": 2`, `"exp": 0`},
		{"invoice", invoiceItem, `"https://t.me/mikan_bot"`, `"javascript:alert(1)"`},
		{"invoice", invoiceItem, `buyer@example.com`, `Buyer <buyer@example.com>`},
		{"invoice", invoiceItem, `"browser_checkout"`, `"tg_id": 777000, "browser_checkout"`},
		{"status", statusItem, `ext-1`, ``},
		{"status", statusItem, `ext-1`, strings.Repeat("e", 257)},
		{"status", statusItem, `{"shop": "500100"}`, `[]`},
		{"refund", refundItem, `ext-1`, `ext 1`},
		{"refund", refundItem, `"minor": 19900`, `"minor": -1`},
	} {
		if a := p.do(c.kind, strings.Replace(c.body, c.was, c.is, 1)).String(); a != "bad_request retry=false" {
			t.Errorf("payment.%s with %s: %s", c.kind, c.is, a)
		}
	}
	wantNothingOfTheBuyer(t, p)
}

// What the panel would not take is the provider's failure, which may pass, and not a refusal.
func TestAnswersAreChecked(t *testing.T) {
	const unavailable = "provider_unavailable retry=true"
	var invoice provider.Invoice
	var status provider.Status
	var notice string
	p, _ := start(t, &shop{
		invoice: func(context.Context, *provider.Call, provider.InvoiceRequest) (provider.Invoice, error) {
			return invoice, nil
		},
		status:  func(context.Context, *provider.Call, string) (provider.Status, error) { return status, nil },
		webhook: func(context.Context, *provider.Call, provider.Notification) (string, error) { return notice, nil },
	})
	for _, invoice = range []provider.Invoice{{PayURL: "https://pay.example.com/1"}, {ExternalID: "ext 1", PayURL: "https://pay.example.com/1"}, {ExternalID: "ext-1"}} {
		if a := p.do("invoice", invoiceItem).String(); a != unavailable {
			t.Errorf("the invoice %+v: %s", invoice, a)
		}
	}
	for _, status = range []provider.Status{{Status: "succeeded", Amount: rubles}, {Status: provider.StatusPaid}, {Status: provider.StatusPaid, Amount: provider.Money{Minor: -1, Currency: "RUB"}}} {
		if a := p.do("status", statusItem).String(); a != unavailable {
			t.Errorf("the status %+v: %s", status, a)
		}
	}
	for id, want := range map[string]string{"": "{}", "a\nb": "bad_request retry=false"} {
		notice = id
		if a := p.do("webhook", webhookItem).String(); a != want {
			t.Errorf("a notification of the invoice %q: %s, want %s", id, a, want)
		}
	}
}

// The admin reads a refusal at the field, and a failure is no verdict on the settings.
func TestCheck(t *testing.T) {
	var says error
	p, _ := start(t, &shop{check: func(context.Context, *provider.Call) error { return says }})
	for _, c := range []struct {
		says error
		want string
	}{
		{provider.BadCredentials("HTTP 401").At("key", nil),
			`{"ok":false,"problems":[{"field":"key","code":"bad_credentials","message":{"en":"The provider refused the keys","ru":"Провайдер не принял ключи"}}]}`},
		{provider.BadCredentials("HTTP 401").At("key", map[string]string{"en": "Take the key of the shop"}),
			`{"ok":false,"problems":[{"field":"key","code":"bad_credentials","message":{"en":"Take the key of the shop"}}]}`},
		{provider.BadSettings("shop", "the shop is closed"), `{"ok":false,"problems":[{"field":"shop","code":"bad_settings","message":{"en":"the shop is closed"}}]}`},
		{&provider.Error{Code: "example_closed"}, `{"ok":false,"problems":[{"field":"","code":"example_closed","message":{"en":"example_closed"}}]}`},
		{provider.ProviderUnavailable("HTTP 502"), "provider_unavailable retry=true"},
		{errors.New("the connection broke"), "provider_unavailable retry=true"},
	} {
		if says = c.says; p.do("check", statusItem).String() != c.want {
			t.Errorf("%v: %s, want %s", c.says, p.do("check", statusItem), c.want)
		}
	}
	says = provider.BadSettings("shop", strings.Repeat("щ", 501))
	if a := p.do("check", statusItem).String(); !strings.Contains(a, strings.Repeat("щ", 500)) || strings.Contains(a, strings.Repeat("щ", 501)) {
		t.Errorf("the message is over what the panel takes: %s", a)
	}
}

// The id of an invoice tied to the buyer's account may have the account in it.
func TestBuyersAccountIsNotInTheJournal(t *testing.T) {
	p, _ := start(t, &shop{invoice: func(_ context.Context, _ *provider.Call, r provider.InvoiceRequest) (provider.Invoice, error) {
		return provider.Invoice{ExternalID: "1.777000.88123", PayURL: "https://pay.example.com/1"}, wanted(r.TgID == 777000)
	}}, `"receipt_email"`, `"telegram_buyer"`)
	body := strings.Replace(invoiceItem, `"receipt_email": "buyer@example.com"`, `"tg_id": 777000`, 1)
	if a := p.do("invoice", body); !a.OK {
		t.Errorf("the invoice: %s", a)
	}
	if a := p.do("invoice", strings.Replace(body, "777000", "0", 1)).String(); a != "bad_request retry=false" {
		t.Errorf("an invoice of nobody: %s", a)
	}
	wantNothingOfTheBuyer(t, p)
}
