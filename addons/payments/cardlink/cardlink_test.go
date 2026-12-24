package main

import (
	"context"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	addon "github.com/Miroshka000/mikan/sdk/addon-go"

	"github.com/getmikan/marketplace/addons/internal/provider"
	"github.com/getmikan/marketplace/addons/internal/provider/providertest"
)

const (
	apiToken    = "72|example-cardlink-token"
	shopID      = "LXZv3R7Q8B"
	billID      = "GkLWvKx3"
	description = "VPN · Месяц"
	returnURL   = "https://panel.example.com/tg"

	refused     = "bad_request retry=false"
	unavailable = "provider_unavailable retry=true"
)

func run(ctx context.Context, opts ...addon.Option) error {
	return provider.Run(ctx, manifestJSON, build, opts...)
}

// The adapter asks Cardlink for the same as its v1 did, byte for byte, and makes the same of the answers.
func TestGoldens(t *testing.T) { providertest.Replay(t, manifestJSON, "testdata/v1", run) }

// newPanel is a panel with the adapter on it and answers for Cardlink.
func newPanel(t *testing.T, answers http.HandlerFunc) *providertest.Panel {
	t.Helper()
	p := providertest.New(t, providertest.Config{Manifest: manifestJSON, Settings: map[string]any{"shop_id": shopID},
		Secrets: map[string]string{"api_token": apiToken}, Provider: providertest.Handler(answers)})
	p.Start(run)
	return p
}

func newBill() map[string]any {
	return map[string]any{"payment_id": 4217, "idempotency_key": "mikan-4217", "description": description, "return_url": returnURL,
		"amount": map[string]any{"minor": 19900, "currency": "RUB", "exp": 2}, "webhook_url": "https://panel.example.com/pay/addon/cardlink/tok"}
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

// signed is a postback with the signature of token over fields of it.
func signed(form url.Values, token string, fields ...string) url.Values {
	var data strings.Builder
	for _, field := range fields {
		data.WriteString(form.Get(field) + ":")
	}
	sum := md5.Sum([]byte(data.String() + token))
	form.Set("SignatureValue", strings.ToUpper(hex.EncodeToString(sum[:])))
	return form
}

func payment() url.Values {
	return url.Values{"OutSum": {"199.00"}, "InvId": {"mikan-4217"}, "TrsId": {billID}, "Status": {"SUCCESS"}, "CurrencyIn": {"RUB"}}
}

// requests are those of the adapter to path; the SDK has a few of its own.
func requests(p *providertest.Panel, path string) []providertest.Call {
	return slices.DeleteFunc(p.Calls(), func(call providertest.Call) bool { return call.Path != path })
}

const checkOfToken = "secrets/api_token/verify"

func postback(body string) providertest.Notification {
	return providertest.Notification{RemoteIP: "203.0.113.5", Header: http.Header{"Content-Type": {"application/x-www-form-urlencoded"}}, Body: []byte(body)}
}

// The panel is asked about the formulas alone whose fields a postback has, and it gives a notification 8
// checks: each of Cardlink's own takes one.
func TestPostbackSignatures(t *testing.T) {
	const genuine, ignored = `{"external_id":"` + billID + `"}`, `{}`
	payout := url.Values{"Amount": {"50010.00000000"}, "TrsId": {"ZqmawDQ9B7l"}, "Status": {"SUCCESS"}, "IsAuto": {"false"}}
	refund := func() url.Values {
		return url.Values{"Amount": {"199.00"}, "Currency": {"RUB"}, "BillId": {billID}, "PaymentId": {"P1"}, "Id": {"R1"}, "InvId": {"mikan-4217"}, "Status": {"SUCCESS"}}
	}
	chargeback := url.Values{"BillId": {billID}, "PaymentId": {"P1"}, "Id": {"C1"}, "InvId": {"mikan-4217"}, "Status": {"SUCCESS"}}
	everything := refund()
	everything.Set("OutSum", "199.00")
	everything.Set("TrsId", billID)
	otherSum := signed(payment(), apiToken, "OutSum", "InvId")
	otherSum.Set("OutSum", "1.00")
	halves := signed(url.Values{"OutSum": {"199.00"}, "TrsId": {billID}, "Status": {"SUCCESS"}}, apiToken, "OutSum", "InvId")
	misformed := payment()
	misformed.Set("SignatureValue", strings.Repeat("Z", 32))
	p := newPanel(t, http.NotFound)
	for _, c := range []struct {
		name, body, want string
		checks           int
	}{
		{"a payment", signed(payment(), apiToken, "OutSum", "InvId").Encode(), genuine, 1},
		{"a payout", signed(payout, apiToken, "Amount", "TrsId").Encode(), ignored, 1},
		{"a refund", signed(refund(), apiToken, "Amount", "Currency", "BillId", "PaymentId", "Id").Encode(), ignored, 1},
		{"a chargeback", signed(chargeback, apiToken, "BillId", "PaymentId", "Id").Encode(), ignored, 1},
		{"a payment by another token", signed(payment(), "72|another-token", "OutSum", "InvId").Encode(), refused, 1},
		{"a payment of another sum", otherSum.Encode(), refused, 1},
		{"all fields there are, forged", signed(everything, "72|another-token", "OutSum", "InvId").Encode(), refused, 4},
		{"no formula whole", halves.Encode(), refused, 0},
		{"a signature that is not hex", misformed.Encode(), refused, 0},
		{"without a signature", payment().Encode(), refused, 0},
		{"nothing", "", refused, 0},
	} {
		before := len(requests(p, checkOfToken))
		got := outcome(p.Notify(t.Context(), postback(c.body)))
		if checks := len(requests(p, checkOfToken)) - before; got != c.want || checks != c.checks {
			t.Errorf("%s: %s after %d checks, want %s after %d", c.name, got, checks, c.want, c.checks)
		}
	}
	// A key the panel cannot read is no proof of a forgery: Cardlink is to send the postback again.
	p.Reenter("api_token")
	if got := outcome(p.HandOver(t.Context(), postback(signed(payment(), apiToken, "OutSum", "InvId").Encode()))); got != unavailable {
		t.Errorf("with the token to enter again: %s", got)
	}
}

// What is no answer of Cardlink's is no refusal: the method is asked again later.
func TestNoAnswer(t *testing.T) {
	const good = `{"success":true,"bill_id":"` + billID + `","link_page_url":"https://cardlink.link/transfer/` + billID + `","status":"SUCCESS","amount":199,"currency_in":"RUB"}`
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
			for kind, body := range map[string]map[string]any{"check": nil, "invoice": newBill(), "status": {"external_id": billID}} {
				ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
				if got := outcome(p.Do(ctx, "payment."+kind, body)); got != unavailable {
					t.Errorf("%s: %s", kind, got)
				}
				cancel()
			}
		})
	}
}

// A bill refused for its return URLs and the one without them are work of one item: the second attempt
// has the time the first one left, and the adapter still answers by itself.
func TestSecondBillWithinTheDeadline(t *testing.T) {
	bills := make(chan bool, 2)
	p := newPanel(t, func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			t.Error(err)
		}
		withURLs := r.PostForm.Has("success_url")
		bills <- withURLs
		if withURLs {
			time.Sleep(600 * time.Millisecond)
			w.WriteHeader(http.StatusUnprocessableEntity)
			return
		}
		<-r.Context().Done()
	})
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	if got := outcome(p.Do(ctx, "payment.invoice", newBill())); got != unavailable {
		t.Errorf("got %s", got)
	}
	if len(bills) != 2 || !<-bills || <-bills {
		t.Error("the bill is to be asked for with the return URLs, then without them")
	}
	if calls := requests(p, "net/fetch"); len(calls) != 2 || calls[0].Item == "" || calls[0].Item != calls[1].Item {
		t.Errorf("the requests are not of one item: %+v", calls)
	}
}

// The admin reads the journal: it tells of both attempts at a bill, and nothing of the buyer or the form.
// The panel of the tests looks for the token itself.
func TestJournal(t *testing.T) {
	p := newPanel(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnprocessableEntity)
		_, _ = io.WriteString(w, `{"message":"`+description+`"}`)
	})
	if got := outcome(p.Do(t.Context(), "payment.invoice", newBill())); got != "cardlink_http_422 retry=false" {
		t.Errorf("a bill invalid either way: %s", got)
	}
	if got := outcome(p.Notify(t.Context(), postback(signed(payment(), "72|another-token", "OutSum", "InvId").Encode()))); got != refused {
		t.Errorf("a forged postback: %s", got)
	}
	journal := p.Journal()
	for _, want := range []string{"trying without them", "without the return URLs as well", "payment_id=4217"} {
		if !strings.Contains(journal, want) {
			t.Errorf("the journal has no %q:\n%s", want, journal)
		}
	}
	for _, private := range []string{description, shopID, returnURL, "199.00"} {
		if strings.Contains(journal, private) {
			t.Errorf("the journal has %q:\n%s", private, journal)
		}
	}
}

// The admin sees a refused token at its field, and Cardlink's own reason when it has one.
func TestCheckNamesTheField(t *testing.T) {
	p := newPanel(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+apiToken {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.WriteHeader(http.StatusForbidden)
		_, _ = io.WriteString(w, `{"success":false,"message":"api:error.ip_access_denied"}`)
	})
	form := map[string]any{"shop_id": shopID}
	if got := outcome(p.Check(t.Context(), form, map[string]string{"api_token": "72|another-token"})); !strings.Contains(got, `"field":"api_token","code":"bad_credentials"`) {
		t.Errorf("a wrong token: %s", got)
	}
	if got := outcome(p.Check(t.Context(), form, map[string]string{"api_token": apiToken})); !strings.Contains(got, `"code":"cardlink_ip_access_denied"`) {
		t.Errorf("an address outside the allowlist: %s", got)
	}
}
