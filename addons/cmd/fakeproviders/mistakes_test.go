package main

import (
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"testing"
)

// TestMistakes: what a provider would refuse, or take and never call paid, does not pass on a stand
// either. Each request is one the fake takes with a single thing changed in it.
func TestMistakes(t *testing.T) {
	long := func(most int) string { return strings.Repeat("я", most+1) }
	bill := url.Values{"amount": {"199.00"}, "currency_in": {"RUB"}, "shop_id": {"shop_id-of-the-stand"}, "order_id": {"mikan-4217"}, "type": {"normal"},
		"ttl": {"86400"}, "description": {"VPN"}, "payment_method": {"SBP"}, "payer_pays_commission": {"1"}}.Encode()
	type change struct{ name, old, new string }
	for _, c := range []struct {
		provider, address, kind, body string
		changes                       []change
	}{
		{"cardlink", "https://cardlink.link/api/v1/bill/create", typeForm, bill, []change{
			{"a bill for many payments, which none makes paid", "type=normal", "type=multi"},
			{"a currency it has not", "currency_in=RUB", "currency_in=rub"},
			{"a method it has not", "payment_method=SBP", "payment_method=sbp"},
			{"a flag in words", "payer_pays_commission=1", "payer_pays_commission=true"},
			{"no time to pay", "ttl=86400", "ttl=24h"},
			{"a long description", "description=VPN", "description=" + url.QueryEscape(long(255))},
		}},
		{"cryptobot", "https://pay.crypt.bot/api/createInvoice", typeJSON,
			`{"currency_type":"fiat","fiat":"RUB","amount":"199.00","payload":"mikan-4217","expires_in":3600,"description":"VPN","paid_btn_name":"callback","paid_btn_url":"https://panel.example.com"}`, []change{
				{"a currency in small letters", "RUB", "rub"},
				{"no time to pay", "3600", "0"},
				{"more than a month to pay", "3600", "2678401"},
				{"a long description", "VPN", long(1024)},
				{"a button it has not", "callback", "back"},
				{"a button to nowhere", "https://panel.example.com", ""},
			}},
		{"cryptobot", "https://pay.crypt.bot/api/getInvoices", typeJSON, `{"status":"active","count":100}`, []change{
			{"a status nobody looks for", "active", "open"},
			{"more than it gives", "100", "1001"},
		}},
		{"platega", "https://app.platega.io/v2/transaction/process", typeJSON,
			`{"paymentDetails":{"amount":199.00,"currency":"RUB"},"description":"VPN","return":"https://panel.example.com","failedUrl":"https://panel.example.com/f"}`, []change{
				{"no description", "VPN", ""},
				{"a long description", "VPN", long(255)},
				{"no address after a failure", "https://panel.example.com/f", ""},
			}},
		{"platega", "https://app.platega.io/transaction/process", typeJSON,
			`{"paymentMethod":2,"paymentDetails":{"amount":199.00,"currency":"RUB"},"description":"VPN","return":"https://panel.example.com","failedUrl":"https://panel.example.com/f"}`, []change{
				{"a method it has not", `"paymentMethod":2`, `"paymentMethod":4`},
			}},
		{"rollypay", "https://rollypay.io/api/v1/payments", typeJSON,
			`{"order_id":"mikan-NEW","amount":"199.00","payment_currency":"RUB","payment_method":"sbp","description":"VPN"}`, []change{
				{"a method it has not", "sbp", "SBP"},
				{"a currency it has not", "RUB", "USD"},
				{"euros by SBP", "RUB", "EUR"},
				{"a long description", "VPN", long(255)},
			}},
		{"yookassa", yooPayments, typeJSON, yooOrder, []change{
			{"money that is held and never taken", `"capture":true`, `"capture":false`},
			{"no page to pay on", `"type":"redirect"`, `"type":"embedded"`},
			{"a long description", "VPN", long(128)},
			{"another payment under a used key", "199.00", "50.00"},
		}},
	} {
		s := newStand(t, netip.Addr{})
		p := s.fleet.named(c.provider)
		shop := account{Credentials: map[string]string{}}
		for _, name := range p.needs {
			shop.Credentials[name] = name + "-of-the-stand"
		}
		s.must(http.MethodPut, "/"+p.name+"/account", shop, nil)
		ask := func(kind, body string) int {
			t.Helper()
			headers := map[string]string{"X-Nonce": newUUID(), "Idempotence-Key": "mikan-4217", "Content-Type": kind,
				"Authorization": "Bearer api_token-of-the-stand", "Crypto-Pay-API-Token": "token-of-the-stand", "X-API-Key": "api_key-of-the-stand",
				"X-MerchantId": "merchant_id-of-the-stand", "X-Secret": "secret-of-the-stand"}
			if p.name == "yookassa" {
				r := http.Request{Header: http.Header{}}
				r.SetBasicAuth("shop_id-of-the-stand", "secret_key-of-the-stand")
				headers["Authorization"] = r.Header.Get("Authorization")
			}
			// RollyPay has one payment for an order.
			status, _, err := s.ask(http.MethodPost, c.address, headers, strings.ReplaceAll(body, "NEW", newUUID()))
			if err != nil {
				t.Fatal(err)
			}
			return status
		}
		if status := ask(c.kind, c.body); status != http.StatusOK {
			t.Errorf("%s: the whole request: %d", c.address, status)
		}
		if status := ask("text/plain", c.body); status/100 != 4 {
			t.Errorf("%s: a body of another type: %d", c.address, status)
		}
		for _, m := range c.changes {
			if body := strings.Replace(c.body, m.old, m.new, 1); body == c.body {
				t.Errorf("%s: %s changes nothing", c.address, m.name)
			} else if status := ask(c.kind, body); status/100 != 4 {
				t.Errorf("%s: %s: %d", c.address, m.name, status)
			}
		}
	}
}

// TestFailedAttempt: at Cardlink a card that is refused leaves the bill open for another one, so an
// adapter that takes FAIL for the end of a bill loses the payment after it.
func TestFailedAttempt(t *testing.T) {
	s := newStand(t, netip.Addr{})
	s.must(http.MethodPut, "/cardlink/account", account{Credentials: map[string]string{"api_token": "token", "shop_id": "shop"}}, nil)
	put(s.fleet.named("cardlink"), bill{ID: "17", Status: "NEW", Amount: "199.00", Currency: "RUB"})
	var b bill
	if s.must(http.MethodPost, "/cardlink/bills/17/pay", payment{Status: "FAIL"}, &b); b.Status != "FAIL" || b.Closed {
		t.Errorf("after a failed attempt: %+v", b)
	}
	if s.must(http.MethodPost, "/cardlink/bills/17/pay", nil, &b); b.Status != "SUCCESS" || !b.Closed {
		t.Errorf("after the next one: %+v", b)
	}
}

// TestPaymentsOfOrder: RollyPay lists payments in an object, which an adapter that wants an array would
// take for no payment at all.
func TestPaymentsOfOrder(t *testing.T) {
	s := newStand(t, netip.Addr{})
	s.must(http.MethodPut, "/rollypay/account", account{Credentials: map[string]string{"api_key": rollyKey, "signing_secret": "whsec"}}, nil)
	put(s.fleet.named("rollypay"), bill{ID: "pay_17", Order: "mikan-4217", Status: "created", Amount: "199.00", Currency: "RUB"})
	_, body, err := s.ask(http.MethodGet, "https://rollypay.io/api/v1/payments?order_id=mikan-4217", map[string]string{"X-API-Key": rollyKey, "X-Nonce": "1"}, "")
	if err != nil || !strings.HasPrefix(string(body), `{"items":[{`) || !strings.HasSuffix(string(body), `"total":1}`) {
		t.Errorf("%s %v", body, err)
	}
}
