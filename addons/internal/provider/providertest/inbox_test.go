package providertest

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	addon "github.com/Miroshka000/mikan/sdk/addon-go"
)

// bare is an adapter without the SDK, which keeps to the limits by itself: what it may not do is here to
// be refused.
type bare struct {
	t     *testing.T
	p     *Panel
	token string
}

func bareAdapter(t *testing.T, p *Panel) *bare {
	b := &bare{t: t, p: p}
	var session struct {
		Token string `json:"token"`
	}
	status, raw := b.send("Bootstrap "+bootstrap, "session", "", "{}")
	if status != http.StatusOK || json.Unmarshal(raw, &session) != nil {
		t.Fatalf("the handshake: %d %s", status, raw)
	}
	b.token = session.Token
	return b
}

func (b *bare) send(authorization, path, item, body string) (int, []byte) {
	req, err := http.NewRequest(http.MethodPost, b.p.server.URL+"/api/v1/addon/"+path, strings.NewReader(body))
	if err != nil {
		b.t.Error(err)
		return 0, nil
	}
	req.Header.Set("Authorization", authorization)
	req.Header.Set("Mikan-Item", item)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		b.t.Error(err)
		return 0, nil
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		b.t.Error(err)
	}
	return resp.StatusCode, raw
}

// post gives the status and the code of a refusal, with its value.
func (b *bare) post(path, item, body string) string {
	status, raw := b.send("Bearer "+b.token, path, item, body)
	var refused struct {
		Detail string `json:"detail"`
		Errors []struct {
			Location string `json:"location"`
			Value    any    `json:"value"`
		} `json:"errors"`
	}
	_ = json.Unmarshal(raw, &refused) // no refusal
	said := fmt.Sprint(status)
	if refused.Detail != "" {
		said += " " + refused.Detail
	}
	if len(refused.Errors) > 0 {
		if v := refused.Errors[0]; v.Value != nil {
			said += fmt.Sprintf(" %v", v.Value)
		} else {
			said += " " + v.Location
		}
	}
	return said
}

// take polls until an item comes.
func (b *bare) take() (id, lease string) {
	b.t.Helper()
	_, raw := b.send("Bearer "+b.token, "inbox/poll", "", `{"lanes": ["payments"], "max": 1, "wait_ms": 10000}`)
	var polled struct {
		Items []struct{ ID, Lease string }
	}
	if err := json.Unmarshal(raw, &polled); err != nil || len(polled.Items) != 1 {
		b.t.Fatalf("a poll gives %s", raw)
	}
	return polled.Items[0].ID, polled.Items[0].Lease
}

// asked has the panel ask for a notification and gives the item in the hands of b.
func (b *bare) asked(ctx context.Context) (id, lease string, outcome <-chan error) {
	b.p.queue.mu.Lock()
	b.p.queue.lastPoll = time.Now()
	b.p.queue.mu.Unlock()
	done := make(chan error, 1)
	go func() {
		_, err := b.p.Notify(ctx, Notification{})
		done <- err
	}()
	id, lease = b.take()
	return id, lease, done
}

// TestAnswers: a lease takes one answer of the contract's form, until the deadline.
func TestAnswers(t *testing.T) {
	p := yookassa(t, nil)
	b := bareAdapter(t, p)
	if _, err := p.Do(t.Context(), kindStatus, map[string]any{"external_id": "42"}); failureOf(t, err).Code != codeUnavailable {
		t.Errorf("without a poll: %v", err)
	}
	_, lease, outcome := b.asked(t.Context())
	for _, step := range []struct{ path, body, want string }{
		{"/extend", `{"ms": 1000}`, "409 lease_not_extendable"},
		{"", `{"ok": false, "error": {"code": "Not a code"}}`, "422 problems_invalid /error/code"},
		{"", `{"ok": false, "error": {"code": "bad_request"}}`, "204"},
		{"", `{"ok": true}`, "404 lease_unknown"},
	} {
		if got := b.post("inbox/"+lease+step.path, "", step.body); got != step.want {
			t.Errorf("%s%s: got %s, want %s", step.path, step.body, got, step.want)
		}
	}
	if f := failureOf(t, <-outcome); f.Code != "bad_request" || f.Retry {
		t.Errorf("the item came to %v", f)
	}

	short, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	_, lease, outcome = b.asked(short)
	if f := failureOf(t, <-outcome); f.Code != codeTimeout || !f.Retry {
		t.Errorf("the late item came to %v", f)
	}
	if got := b.post("inbox/"+lease, "", `{"ok": true}`); got != "404 lease_unknown" {
		t.Errorf("an answer past the deadline: %s", got)
	}
}

// TestNinthFetch: one request more than the panel makes at once is refused and not kept waiting.
func TestNinthFetch(t *testing.T) {
	arrived, release := make(chan struct{}, fetchesAtOnce), make(chan struct{})
	p := yookassa(t, func(http.ResponseWriter, *http.Request) {
		arrived <- struct{}{}
		<-release
	})
	b := bareAdapter(t, p)
	const request = `{"method": "GET", "url": "https://api.yookassa.ru/v3/me"}`
	var eight sync.WaitGroup
	for range fetchesAtOnce {
		eight.Go(func() {
			if got := b.post("net/fetch", "", request); got != "200" {
				t.Errorf("one of eight: %s", got)
			}
		})
	}
	for range fetchesAtOnce {
		<-arrived
	}
	if got := b.post("net/fetch", "", request); got != "429 rate_limited net_fetch" {
		t.Errorf("the ninth: %s", got)
	}
	close(release)
	eight.Wait()
}

// TestChecksOfSignatures: a notification bounds the checks of its own, and the failures of the hour all
// the others.
func TestChecksOfSignatures(t *testing.T) {
	p := yookassa(t, nil)
	b := bareAdapter(t, p)
	check := func(item, alg string) string {
		return b.post("secrets/secret_key/verify", item, `{"alg": "`+alg+`", "data": "a", "mac": "00"}`)
	}
	item, _, _ := b.asked(t.Context())
	for range p.contract.point.Verify.PerItemMax {
		if got := check(item, "md5-colon-secret"); got != "200" {
			t.Errorf("a check of the notification: %s", got)
		}
	}
	for name, got := range map[string]string{"one more": check(item, "md5-colon-secret"), "without an item": check("", "md5-colon-secret"),
		"of another": check("pay_webhook_99", "md5-colon-secret"), "unknown": check(item, "md4")} {
		if got != "422 validation body.alg" {
			t.Errorf("%s: %s", name, got)
		}
	}
	for range failuresMax {
		if got := check("", "hmac-sha256"); got != "200" {
			t.Errorf("a check of any addon: %s", got)
		}
	}
	if got := check("", "hmac-sha256"); got != "429 rate_limited verify_failures" {
		t.Errorf("past the failures of an hour: %s", got)
	}
	p.Advance(failuresWindow)
	if got := check("", "hmac-sha256"); got != "200" {
		t.Errorf("an hour later: %s", got)
	}
	for body, want := range map[string]string{`{"alg": "equal", "data": "a", "mac": "00"}`: "422 validation body.mac",
		`{"alg": "hmac-sha256", "data": "a", "mac": "00", "mac_encoding": "utf8"}`: "422 validation body.mac_encoding"} {
		if got := b.post("secrets/secret_key/verify", "", body); got != want {
			t.Errorf("%s: got %s, want %s", body, got, want)
		}
	}
	for path, want := range map[string]string{"secrets/secret_key/hmac": "403 secret_ref_only secret_key", "secrets/none/verify": "404 secret_unknown none"} {
		if got := b.post(path, "", `{"alg": "hmac-sha256", "data": "a", "mac": "00"}`); got != want {
			t.Errorf("%s: got %s, want %s", path, got, want)
		}
	}
	if got := b.post("secrets/secret_key/verify", "", `{"alg": "equal", "data": "a"}`); got != "403 secret_ref_only secret_key" {
		t.Errorf("a comparison with a secret that has hosts: %s", got)
	}
}

// TestNotify: a header with the very value of a secret comes as the name of the secret, and one that
// only claims to be it does not come at all.
func TestNotify(t *testing.T) {
	const key = "platega_example_key"
	p := New(t, Config{Manifest: manifestOf(t, "platega"), Settings: map[string]any{"merchant_id": "5b0c6f0e-2d4a-4f7e-9c3b-8a1d2e3f4a5b"},
		Secrets: map[string]string{"secret": key}})
	var got struct {
		Headers map[string][]string `json:"headers"`
		Secret  map[string]string   `json:"secret_headers"`
		Body    []byte              `json:"body_base64"`
	}
	p.Start(adapterOf(func(_ *addon.Ctx, it *addon.Item) (any, error) {
		clear(got.Headers)
		clear(got.Secret)
		return struct{}{}, json.Unmarshal(it.Body, &got)
	}))
	for sent, want := range map[string]string{key: "secret", key + " ": "", "wrong": ""} {
		_, err := p.Notify(t.Context(), Notification{RemoteIP: "203.0.113.7", Body: []byte("\xff{}"), Header: http.Header{
			"X-Secret": {sent}, "X-MerchantId": {"m"}, "Cookie": {"a=b"}, "X-Forwarded-For": {"10.0.0.1"}, "Authorization": {sent}}})
		if err != nil {
			t.Fatal(err)
		}
		_, dropped := got.Secret["Authorization"]
		if got.Secret["X-Secret"] != want || dropped || len(got.Headers) != 1 || got.Headers["X-Merchantid"] == nil || !bytes.Equal(got.Body, []byte("\xff{}")) {
			t.Errorf("X-Secret %q comes as %+v", sent, got)
		}
	}
}

// TestSecretToReenter: a value the panel cannot read is as good as none, with a reason of its own.
func TestSecretToReenter(t *testing.T) {
	p := yookassa(t, nil)
	p.Reenter("secret_key")
	b := bareAdapter(t, p)
	const request = `{"method": "GET", "url": "https://api.yookassa.ru/v3/me", "secrets": ["secret_key"]}`
	if got := b.post("net/fetch", "", request); got != "409 secret_unset reenter" {
		t.Errorf("got %s", got)
	}
	p.Save(map[string]any{"shop_id": "500100"}, map[string]string{"secret_key": otherKey})
	if got := b.post("net/fetch", "", request); got != "200" {
		t.Errorf("saved again: %s", got)
	}
}

// TestNotificationWithoutTheSecret: the panel could not tell the key in a header from any other text, so
// the adapter gets no notification until the admin has entered it.
func TestNotificationWithoutTheSecret(t *testing.T) {
	const key = "platega_example_key"
	p := New(t, Config{Manifest: manifestOf(t, "platega"), Secrets: map[string]string{"secret": key}})
	p.Start(adapterOf(func(*addon.Ctx, *addon.Item) (any, error) { return struct{}{}, nil }))
	withKey := Notification{Header: http.Header{"X-Secret": {key}}}
	p.Reenter("secret")
	for _, state := range []string{"to be entered again", "not entered"} {
		if _, err := p.Notify(t.Context(), withKey); err == nil {
			t.Errorf("with a key %s the adapter gets the notification", state)
		} else if f := failureOf(t, err); f.Code != codeUnavailable || !f.Retry {
			t.Errorf("with a key %s: %v", state, f)
		}
		p.Save(nil, nil)
	}
	p.Save(nil, map[string]string{"secret": key})
	if _, err := p.Notify(t.Context(), withKey); err != nil {
		t.Errorf("the key entered: %v", err)
	}
}

// witness is a test that goes on after a failure and tells of it.
type witness struct {
	testing.TB
	mu       sync.Mutex
	failures []string
	ends     []func()
}

func (w *witness) Helper()          {}
func (w *witness) Cleanup(f func()) { w.ends = append(w.ends, f) }
func (w *witness) Failed() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return len(w.failures) > 0
}

func (w *witness) Logf(string, ...any) {
}

func (w *witness) Errorf(format string, args ...any) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.failures = append(w.failures, fmt.Sprintf(format, args...))
}

func (w *witness) end() []string {
	for len(w.ends) > 0 {
		last := w.ends[len(w.ends)-1]
		w.ends = w.ends[:len(w.ends)-1]
		last()
	}
	return w.failures
}

// TestLeaks: a test fails when the adapter gets the value of a secret, in any of its forms, or writes it
// into the journal.
func TestLeaks(t *testing.T) {
	cases := map[string]struct {
		id  string // of the invoice in the item
		log string
		bad bool
	}{
		"nothing":           {id: "42"},
		"as it is":          {id: "a" + shopKey, bad: true},
		"in base64":         {id: "eHhsaXZlX2V4YW1wbGVfa2V5XzAwMHh4", bad: true},
		"in hex":            {id: fmt.Sprintf("%X", shopKey), bad: true},
		"in the journal":    {id: "42", log: shopKey, bad: true},
		"another's journal": {id: "42", log: otherKey},
	}
	for name, c := range cases {
		w := &witness{TB: t}
		p := yookassa(w, nil)
		p.Start(adapterOf(func(ctx *addon.Ctx, _ *addon.Item) (any, error) {
			ctx.Log.Info("asked", "with", c.log)
			return nil, addon.Fail("no_invoice", false, errors.New("none"))
		}))
		_, err := p.Do(t.Context(), kindStatus, map[string]any{"external_id": c.id})
		if failureOf(t, err).Code != "no_invoice" {
			t.Errorf("%s: %v", name, err)
		}
		if failures := w.end(); len(failures) > 0 != c.bad {
			t.Errorf("%s: the test fails with %q", name, failures)
		} else if strings.Contains(strings.Join(failures, ""), shopKey) {
			t.Errorf("%s: the failure has the key in it", name)
		}
	}
}
