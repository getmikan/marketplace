package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	addon "github.com/Miroshka000/mikan/sdk/addon-go"

	"github.com/getmikan/marketplace/addons/internal/provider"
	"github.com/getmikan/marketplace/addons/internal/provider/providertest"
)

const (
	shopID  = "123456"
	shopKey = "live_example-key-for-tests"

	paymentID  = "2f1c0000-000f-5000-8000-000000000001"
	paidRubles = `{"id":"` + paymentID + `","status":"succeeded","amount":{"value":"199.00","currency":"RUB"}}`

	unavailable = "provider_unavailable retry=true"
	badRequest  = "bad_request retry=false"
)

func run(ctx context.Context, opts ...addon.Option) error {
	return provider.Run(ctx, manifestJSON, build, opts...)
}

// yooKassaAPI is YooKassa as a test has it.
type yooKassaAPI func(r *http.Request) (*http.Response, error)

func (a yooKassaAPI) RoundTrip(r *http.Request) (*http.Response, error) { return a(r) }

func answer(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body))}
}

// answers gives the bodies one after another, whatever is asked.
func answers(bodies ...string) yooKassaAPI {
	return func(*http.Request) (*http.Response, error) {
		if len(bodies) == 0 {
			return nil, errors.New("a request too many")
		}
		body := bodies[0]
		bodies = bodies[1:]
		return answer(http.StatusOK, body), nil
	}
}

func newPanel(t *testing.T, api yooKassaAPI) *providertest.Panel {
	t.Helper()
	p := providertest.New(t, providertest.Config{Manifest: manifestJSON, Provider: api,
		Settings: map[string]any{"shop_id": shopID, "receipt_vat_code": "6"}, Secrets: map[string]string{secretKey: shopKey}})
	p.Start(run)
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

func order(change map[string]any) map[string]any {
	body := map[string]any{"payment_id": 4217, "idempotency_key": "mikan-4217", "amount": rubles(19900), "description": "VPN",
		"return_url": "https://panel.example.com/tg", "webhook_url": ""}
	maps.Copy(body, change)
	return body
}

func rubles(minor int64) map[string]any {
	return map[string]any{"minor": minor, "currency": "RUB", "exp": 2}
}

func refundOf(minor int64) map[string]any {
	return map[string]any{"external_id": paymentID, "amount": rubles(minor), "idempotency_key": "mikan-refund-1"}
}

var statusOf = map[string]any{"external_id": paymentID}

func TestGoldens(t *testing.T) { providertest.Replay(t, manifestJSON, "testdata/v1", run) }

// The panel moves the settings and the keys of protocol v1 by the names of mikan's sample.
func TestManifestIsTheSample(t *testing.T) {
	sample, err := os.ReadFile("../../internal/provider/providertest/testdata/manifests/yookassa.json")
	if err != nil {
		t.Fatal(err)
	}
	var got, want map[string]any
	if err := errors.Join(json.Unmarshal(provider.Manifest(manifestJSON), &got), json.Unmarshal(sample, &want)); err != nil {
		t.Fatal(err)
	}
	delete(got, "version")
	delete(want, "version")
	if !reflect.DeepEqual(got, want) {
		t.Errorf("mikan.addon.json is\n%v\nand the sample\n%v", got, want)
	}
}

// The admin may change the shop and its key at once, and neither is saved yet.
func TestCheckTakesTheShopOfTheForm(t *testing.T) {
	const newShop, newKey = "654321", "test_another-key-for-tests"
	p := newPanel(t, func(r *http.Request) (*http.Response, error) {
		if shop, key, _ := r.BasicAuth(); shop != newShop || key != newKey {
			return answer(http.StatusUnauthorized, `{"type":"error","code":"invalid_credentials"}`), nil
		}
		return answer(http.StatusOK, `{"account_id":"`+newShop+`"}`), nil
	})
	const refused = `{"ok":false,"problems":[{"field":"secret_key","code":"bad_credentials","message":` +
		`{"en":"YooKassa refused the shop ID or the secret key","ru":"ЮKassa не приняла shopId или секретный ключ"}}]}`
	for _, c := range []struct{ shop, key, want string }{
		{newShop, newKey, `{"ok":true}`},
		{shopID, newKey, refused},
		{newShop, "test_a-wrong-key-for-tests", refused},
	} {
		got := outcome(p.Check(t.Context(), map[string]any{"shop_id": c.shop}, map[string]string{secretKey: c.key}))
		if got != c.want {
			t.Errorf("the shop %s: %s, want %s", c.shop, got, c.want)
		}
	}
}

func TestNoAnswerOfYooKassa(t *testing.T) {
	const answerMax = 1 << 20 // of the panel
	for name, api := range map[string]yooKassaAPI{
		"a redirect": func(r *http.Request) (*http.Response, error) {
			if r.URL.Path != "/v3/payments/"+paymentID {
				t.Errorf("the key went on to %s", r.URL.Path)
			}
			moved := answer(http.StatusFound, paidRubles)
			moved.Header.Set("Location", "https://api.yookassa.ru/v3/elsewhere")
			return moved, nil
		},
		"too long an answer": answers(paidRubles + strings.Repeat(" ", answerMax+1-len(paidRubles))),
		"silence": func(r *http.Request) (*http.Response, error) {
			<-r.Context().Done()
			return nil, r.Context().Err()
		},
	} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
			defer cancel()
			if got := outcome(newPanel(t, api).Do(ctx, "payment.status", statusOf)); got != unavailable {
				t.Errorf("%s, want %s", got, unavailable)
			}
		})
	}
}

// An invoice without a page, or by an id nobody can ask about later, is not one to sell.
func TestInvoiceHasToBeUsable(t *testing.T) {
	const page = `"confirmation":{"confirmation_url":"https://yoomoney.ru/checkout/payments/v2/contract?orderId=1"}`
	for id, want := range map[string]string{
		paymentID: `{"external_id":"` + paymentID + `","pay_url":"https://yoomoney.ru/checkout/payments/v2/contract?orderId=1"}`,
		"":        unavailable,
		"../me":   unavailable,
	} {
		p := newPanel(t, answers(`{"id":"`+id+`",`+page+`}`))
		if got := outcome(p.Do(t.Context(), "payment.invoice", order(nil))); got != want {
			t.Errorf("the id %q: %s, want %s", id, got, want)
		}
	}
}

// The answer to the first refund is lost on the way, and the panel asks for it again.
func TestRefundAskedTwiceIsMadeOnce(t *testing.T) {
	made := map[string]string{}
	lost := false
	p := newPanel(t, func(r *http.Request) (*http.Response, error) {
		if r.Method == http.MethodGet {
			return answer(http.StatusOK, paidRubles), nil
		}
		body, err := io.ReadAll(r.Body)
		if err != nil {
			return nil, err
		}
		made[r.Header.Get("Idempotence-Key")] = string(body)
		if !lost {
			lost = true
			return nil, errors.New("the connection broke")
		}
		return answer(http.StatusOK, `{"id":"rf-1","status":"succeeded"}`), nil
	})
	for _, want := range []string{unavailable, `{}`, `{}`} {
		if got := outcome(p.Do(t.Context(), "payment.refund", refundOf(19900))); got != want {
			t.Fatalf("%s, want %s", got, want)
		}
	}
	// The key is that of the adapter of protocol v1, which may have begun the refund.
	const key = "mikan-refund-e50ec0fefd01e00e5f582c7bcd720fc4"
	want := map[string]string{key: `{"amount":{"value":"199.00","currency":"RUB"},"payment_id":"` + paymentID + `"}`}
	if !reflect.DeepEqual(made, want) {
		t.Errorf("the refunds by their keys: %v, want %v", made, want)
	}
}

func TestRefundIsRefused(t *testing.T) {
	const refunded = `{"id":"rf-1","status":"succeeded"}`
	for name, c := range map[string]struct {
		api  yooKassaAPI
		want string
	}{
		"of a payment in another currency": {answers(strings.Replace(paidRubles, "RUB", "USD", 1), refunded), badRequest},
		"by an answer about no refund":     {answers(paidRubles, `{}`), unavailable},
	} {
		if got := outcome(newPanel(t, c.api).Do(t.Context(), "payment.refund", refundOf(19900))); got != c.want {
			t.Errorf("%s: %s, want %s", name, got, c.want)
		}
	}
}

// The first and the last address of every network, and those next to them.
func TestAddressesOfYooKassa(t *testing.T) {
	for ip, want := range map[string]bool{
		"185.71.75.255": false, "185.71.76.0": true, "185.71.76.31": true, "185.71.76.32": false,
		"185.71.76.255": false, "185.71.77.0": true, "185.71.77.31": true, "185.71.77.32": false,
		"77.75.152.255": false, "77.75.153.0": true, "77.75.153.127": true, "77.75.153.128": false,
		"77.75.154.127": false, "77.75.154.128": true, "77.75.154.255": true, "77.75.155.0": false,
		"77.75.156.10": false, "77.75.156.11": true, "77.75.156.12": false,
		"77.75.156.34": false, "77.75.156.35": true, "77.75.156.36": false,
		"2a02:517f:ffff::1": false, "2a02:5180::": true, "2a02:5180:ffff:ffff:ffff:ffff:ffff:ffff": true, "2a02:5181::": false,
		"::ffff:185.71.76.31": true, "::ffff:185.71.76.32": false, "::ffff:b947:4c1f": true, "::185.71.76.31": false,
		"2a02:5180::1%eth0": false, " 185.71.76.10": false, "185.71.76.10, 203.0.113.7": false, "185.71.76.010": false,
	} {
		if got := fromYooKassa(ip); got != want {
			t.Errorf("%q: %t, want %t", ip, got, want)
		}
	}
}

func TestNotifications(t *testing.T) {
	p := newPanel(t, answers())
	const yooKassaIP, named, noInvoice = "185.71.76.10", `{"external_id":"` + paymentID + `"}`, `{}`
	p.Reenter(secretKey) // no key is needed to know who sent a notification
	for _, c := range []struct {
		name, from, event string
		header            http.Header
		want              string
	}{
		{"held money", yooKassaIP, "payment.waiting_for_capture", nil, named},
		{"a saved card", yooKassaIP, "payment_method.active", nil, noInvoice},
		{"a payout", yooKassaIP, "payout.succeeded", nil, noInvoice},
		{"an address in the headers alone", "203.0.113.7", "payment.succeeded",
			http.Header{"X-Forwarded-For": {yooKassaIP}, "X-Client-Ip": {yooKassaIP}}, badRequest},
	} {
		body := []byte(`{"type":"notification","event":"` + c.event + `","object":{"id":"` + paymentID + `"}}`)
		if got := outcome(p.Notify(t.Context(), providertest.Notification{RemoteIP: c.from, Header: c.header, Body: body})); got != c.want {
			t.Errorf("%s: %s, want %s", c.name, got, c.want)
		}
	}
	// The panel asks for the status next, and without the key YooKassa sends the notification again.
	if got := outcome(p.Do(t.Context(), "payment.status", statusOf)); got != unavailable {
		t.Errorf("the status without the key: %s, want %s", got, unavailable)
	}
}

// The panel of the tests looks for the key; what is the buyer's nobody else would notice.
func TestJournalHasNothingOfTheBuyer(t *testing.T) {
	const email, description = "buyer@example.com", "a year of VPN for Pat"
	echo, err := json.Marshal(map[string]string{"code": email, "parameter": description, "description": email + description})
	if err != nil {
		t.Fatal(err)
	}
	for _, api := range []yooKassaAPI{
		answers(paidRubles),
		answers("<html>" + email + description),
		func(*http.Request) (*http.Response, error) { return answer(http.StatusBadRequest, string(echo)), nil },
	} {
		p := newPanel(t, api)
		if _, err := p.Do(t.Context(), "payment.invoice", order(map[string]any{"receipt_email": email, "description": description})); err == nil {
			t.Error("an invoice without a page is taken")
		}
		for _, private := range []string{email, description, shopID} {
			if strings.Contains(p.Journal(), private) {
				t.Errorf("%q is in the journal:\n%s", private, p.Journal())
			}
		}
	}
}
