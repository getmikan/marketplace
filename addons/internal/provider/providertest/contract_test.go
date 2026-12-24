package providertest

import (
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"testing"

	addon "github.com/Miroshka000/mikan/sdk/addon-go"
)

// TestExamples: the forms this panel holds the adapters to take the examples of the contract.
func TestExamples(t *testing.T) {
	c, err := readContract()
	if err != nil {
		t.Fatal(err)
	}
	if len(c.point.Items) != 5 {
		t.Fatalf("the lane has the kinds %v", c.point.Items)
	}
	for _, kind := range c.point.Items {
		example := c.inbox.Kinds[kind]
		if err := c.checkBody(kind, example.Body); err != nil {
			t.Errorf("%s: %v", kind, err)
		}
		if f := c.checkResult(kind, example.Result, []string{"yoomoney.ru"}); f != nil {
			t.Errorf("%s: %v", kind, f)
		}
	}
}

// TestResultsNotTaken: what the panel refuses of an adapter, by the code billing gets.
func TestResultsNotTaken(t *testing.T) {
	c, err := readContract()
	if err != nil {
		t.Fatal(err)
	}
	invoice := func(address string) string { return `{"external_id": "42", "pay_url": ` + strconv.Quote(address) + `}` }
	cases := []struct{ name, kind, result, code string }{
		{"no fields", kindStatus, `{}`, codeBadAnswer},
		{"no object", kindStatus, `[]`, codeBadAnswer},
		{"unknown status", kindStatus, `{"status": "new", "amount": {"minor": 1, "currency": "RUB", "exp": 2}}`, codeBadAnswer},
		{"rubles", kindStatus, `{"status": "paid", "amount": {"minor": 1, "currency": "RUB", "exp": 0}}`, codeBadAnswer},
		{"below zero", kindStatus, `{"status": "paid", "amount": {"minor": -1, "currency": "RUB", "exp": 2}}`, codeBadAnswer},
		{"half a kopeck", kindStatus, `{"status": "paid", "amount": {"minor": 1.5, "currency": "RUB", "exp": 2}}`, codeBadAnswer},
		{"v1's amount", kindStatus, `{"status": "paid", "amount": 100, "currency": "RUB"}`, codeBadAnswer},
		{"empty id", kindWebhook, `{"external_id": ""}`, codeBadAnswer},
		{"about no invoice", kindWebhook, `{}`, ""},
		{"nothing for a refund", kindRefund, ``, ""},
		{"code of a problem", kindCheck, `{"ok": false, "problems": [{"field": "a", "code": "Bad Key"}]}`, codeBadAnswer},
		{"space in the id", kindInvoice, `{"external_id": "4 2", "pay_url": "https://t.me/a"}`, codeBadAnswer},
		{"http", kindInvoice, invoice("http://t.me/a"), codeCheckoutHost},
		{"another host", kindInvoice, invoice("https://a.t.me/a"), codeCheckoutHost},
		{"a user", kindInvoice, invoice("https://t.me@evil.example/a"), codeCheckoutHost},
		{"a user of the host", kindInvoice, invoice("https://evil.example@t.me/a"), codeCheckoutHost},
		{"a port", kindInvoice, invoice("https://t.me:8443/a"), codeCheckoutHost},
		{"too long", kindInvoice, invoice("https://t.me/" + strings.Repeat("a", payURLMax)), codeCheckoutHost},
		{"the port of https", kindInvoice, invoice("https://T.ME:443/a"), ""},
	}
	for _, tc := range cases {
		f := c.checkResult(tc.kind, json.RawMessage(tc.result), []string{"t.me"})
		if tc.code == "" && f != nil || tc.code != "" && (f == nil || f.Code != tc.code || f.Retry != (tc.code == codeBadAnswer)) {
			t.Errorf("%s: got %v, want %q", tc.name, f, tc.code)
		}
	}
}

// TestVectors: /verify takes the vectors of the contract by the SDK, for a notification in hand.
func TestVectors(t *testing.T) {
	c, err := readContract()
	if err != nil {
		t.Fatal(err)
	}
	if len(c.point.Verify.Vectors) == 0 {
		t.Fatal("the contract has no vectors")
	}
	for _, v := range c.point.Verify.Vectors {
		data := v.DataBase64
		if v.Data != "" {
			data = []byte(v.Data)
		}
		p := New(t, Config{Manifest: manifestOf(t, "yookassa"), Secrets: map[string]string{"secret_key": v.Secret}})
		p.Start(adapterOf(func(ctx *addon.Ctx, _ *addon.Item) (any, error) {
			fits, err := ctx.Secrets.Verify(ctx, "secret_key", v.Alg, data, v.MAC)
			other, errOther := ctx.Secrets.Verify(ctx, "secret_key", v.Alg, append([]byte("x"), data...), v.MAC)
			if !fits || other || err != nil || errOther != nil {
				return nil, addon.Fail("wrong", false, errors.Join(err, errOther))
			}
			return struct{}{}, nil
		}))
		if _, err := p.Notify(t.Context(), Notification{}); err != nil {
			t.Errorf("%s of %q: %v", v.Alg, data, err)
		}
	}
}
