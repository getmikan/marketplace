package provider_test

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/getmikan/marketplace/addons/internal/provider"
)

// What comes of a request to the provider, for the payment and for the provider of a notification.
func TestFailuresOfFetch(t *testing.T) {
	p, _ := start(t, asking())
	const (
		unavailable = "provider_unavailable retry=true"
		mistake     = "adapter_misconfigured retry=false"
	)
	for name, c := range map[string]struct {
		ask    func(http.ResponseWriter, *http.Request)
		want   string
		reason string // in the journal
	}{
		"no value yet":               {refused(409, "secret_unset", "key"), unavailable, "secret_unset"},
		"no answer of the provider":  {refused(502, "fetch_failed", "too_large"), unavailable, "fetch_failed"},
		"a silent provider":          {refused(504, "fetch_timeout", ""), unavailable, "fetch_timeout"},
		"no traffic left":            {refused(429, "budget_exhausted", "egress_mib_per_day"), unavailable, "budget_exhausted"},
		"a failure of the panel":     {refused(500, "", ""), unavailable, "500"},
		"a panel that breaks off":    {func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) }, unavailable, "no answer of the panel"},
		"a redirect":                 {fetched(302, ""), unavailable, "HTTP 302"},
		"a host of no manifest":      {refused(403, "egress_denied", "host"), mistake, "hint of egress_denied; body.url host"},
		"a secret for another host":  {refused(403, "secret_host_denied", "key"), mistake, "hint of secret_host_denied"},
		"a secret of no manifest":    {refused(404, "secret_unknown", "key"), mistake, "secret_unknown"},
		"a request of no form":       {refused(422, "validation", "header_value"), mistake, "header_value"},
		"a request over the limit":   {refused(413, "body_too_large", ""), mistake, "body_too_large"},
		"what a later panel may say": {refused(403, "later_code", ""), unavailable, "later_code"},
	} {
		p.ask = c.ask
		before := len(p.requests())
		if a := p.do("status", statusItem).String(); a != c.want {
			t.Errorf("%s: %s, want %s", name, a, c.want)
		}
		if n := len(p.requests()) - before; n != 1 {
			t.Errorf("%s: the request went %d times", name, n)
		}
		if !strings.Contains(p.journal.String(), c.reason) {
			t.Errorf("%s: the journal does not have %q", name, c.reason)
		}
	}
	for _, text := range []string{"evil.example", "the-value-sent"} {
		if strings.Contains(p.journal.String(), text) {
			t.Errorf("%s is in the journal", text)
		}
	}
}

func TestFetch(t *testing.T) {
	var got provider.Response
	p, _ := start(t, &shop{refund: func(ctx context.Context, c *provider.Call, _ string, _ provider.Money) (err error) {
		got, err = c.Fetch(ctx, provider.Request{Method: "POST", URL: "https://api.example.com/refunds?a=1", Header: map[string]string{"X-Key-Of-Shop": "7"},
			Body: []byte(`{"a":1}`), Secrets: []string{"key"}})
		return err
	}})
	var tries atomic.Int32
	p.ask = func(w http.ResponseWriter, r *http.Request) {
		if tries.Add(1) == 1 { // the panel has not sent it: the one refusal after which it goes again
			reply(w, http.StatusTooManyRequests, `{"status": 429, "detail": "rate_limited"}`)
			return
		}
		fetched(422, `{"code":"shop_closed"}`)(w, r)
	}
	if a := p.do("refund", refundItem); !a.OK || got.Status != 422 || string(got.Body) != `{"code":"shop_closed"}` || got.Header.Get("location") == "" {
		t.Fatalf("%s, the response %+v", a, got)
	}
	asked := p.requests()
	if len(asked) != 2 {
		t.Fatalf("%d requests, want the one put off and its repeat", len(asked))
	}
	body := asked[1].body
	if asked[1].item == "" || body["method"] != "POST" || body["url"] != "https://api.example.com/refunds?a=1" || body["body"] != `{"a":1}` ||
		fmt.Sprint(body["headers"], body["secrets"]) != "map[X-Key-Of-Shop:7] [key]" {
		t.Errorf("the panel is asked for %v by the item %q", body, asked[1].item)
	}
	// What is left of the limit when the request goes out: a slow machine is a little below it.
	if ms, _ := body["timeout_ms"].(float64); ms > 15000 || ms < 14000 {
		t.Errorf("the provider is waited for %v ms, want 15000 at most", ms)
	}
}

// A request takes no longer than its item lives, less a second for the answers on their way back.
func TestFetchKeepsToTheDeadline(t *testing.T) {
	p, _ := start(t, asking())
	p.ask = fetched(200, "{}")
	if a := <-p.put("status", 5*time.Second, statusItem); !a.OK {
		t.Fatalf("within the deadline: %s", a)
	}
	if ms := p.requests()[0].body["timeout_ms"].(float64); ms > 4000 || ms < 3000 {
		t.Errorf("the provider is waited for %v ms of an item of 5000", ms)
	}
	if a := (<-p.put("status", time.Second, statusItem)).String(); a != "provider_unavailable retry=true" || len(p.requests()) != 1 {
		t.Errorf("an item with no time left: %s, %d requests", a, len(p.requests()))
	}
}

// Sixteen items at a time are what the lane gives, and eight requests what net/fetch takes. The others
// wait, and are given the time that is left when they go.
func TestFetchesAtOnce(t *testing.T) {
	const (
		items, most = 16, 8
		deadline    = 10 * time.Second
		held        = time.Second
	)
	var flying, tooMany atomic.Int32
	full, release := make(chan struct{}), make(chan struct{})
	filled := sync.OnceFunc(func() { close(full) })
	p, _ := start(t, asking())
	p.ask = func(w http.ResponseWriter, r *http.Request) {
		defer flying.Add(-1)
		switch n := flying.Add(1); {
		case n > most:
			tooMany.Add(1)
		case n == most:
			filled()
		}
		<-release
		fetched(200, "{}")(w, r)
	}
	var answers []chan answer
	for range items {
		answers = append(answers, p.put("status", deadline, statusItem))
	}
	<-full
	time.Sleep(held) // the ninth would come now
	if n := len(p.requests()); n != most {
		t.Errorf("%d requests are on their way", n)
	}
	close(release)
	for _, answered := range answers {
		if a := <-answered; !a.OK {
			t.Errorf("an item is answered %s", a)
		}
	}
	if n := tooMany.Load(); n > 0 {
		t.Errorf("%d requests over the %d at once", n, most)
	}
	for _, a := range p.requests()[most:] { // one of an item that came late has waited for less than held
		if ms := a.body["timeout_ms"].(float64); ms > float64((deadline - held/2 - time.Second).Milliseconds()) {
			t.Errorf("a request that waited gives the provider %v ms", ms)
		}
	}
}
