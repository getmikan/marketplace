package main

import (
	"io"
	"log/slog"
	"mime"
	"net/http"
	"path"
	"sync"
	"time"
	"unicode/utf8"
)

// bodyMax bounds a request to a provider: the longest one of an adapter is a few KiB.
const bodyMax = 64 << 10

// handler answers a request with the right key; the provider is locked while it runs.
type handler func(r *http.Request, body []byte) answer

// provider is one fake: what is its own comes from its file, the rest is the same for all.
type provider struct {
	name, host string
	// needs are the credentials of a shop, by the names of the adapter's form, and signer is the one
	// that signs notifications, "" at a provider that signs nothing.
	needs  []string
	signer string
	words  words
	// takes is the Content-Type of what the API is sent.
	takes string
	// routes are the methods of the API by the patterns of http.ServeMux.
	routes map[string]handler
	// known tells whether a request has the key of the shop; stranger is the answer when it has not,
	// lost the one at a path the API does not have.
	known          func(r *http.Request) bool
	stranger, lost answer
	// notice is what the provider sends about a bill, signed for the shop; none when it sends nothing.
	notice func(shop account, b bill) (notice, bool)
	// controls are the calls of the control port this provider alone has.
	controls map[string]func(body []byte) (any, error)
	// sender sends the true notifications of a provider that is told by its address.
	sender *http.Client

	log   *slog.Logger
	mux   *http.ServeMux
	now   func() time.Time
	newID func() string

	mu     sync.Mutex
	shop   account
	outage outage
	bills  ledger
}

func (p *provider) open(log *slog.Logger) {
	p.log, p.mux, p.now = log.With("provider", p.name), http.NewServeMux(), time.Now
	for pattern, h := range p.routes {
		p.mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) { p.serve(w, r, h) })
	}
}

func (p *provider) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// The mux redirects a path that is not clean, which no provider does.
	if _, pattern := p.mux.Handler(r); pattern == "" || path.Clean(r.URL.Path) != r.URL.Path {
		p.log.Warn("unknown path", "method", r.Method, "path", shorten(r.URL.Path))
		p.lost.write(w)
		return
	}
	p.mux.ServeHTTP(w, r)
}

func (p *provider) serve(w http.ResponseWriter, r *http.Request, h handler) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, bodyMax))
	if err != nil {
		answer{status: http.StatusRequestEntityTooLarge}.write(w)
		return
	}
	a, silent := p.answer(r, body, h)
	if silent {
		p.log.Info("request held", "method", r.Method, "path", shorten(r.URL.Path))
		<-r.Context().Done()
		panic(http.ErrAbortHandler)
	}
	p.log.Info("request", "method", r.Method, "path", shorten(r.URL.Path), "status", a.status)
	a.write(w)
}

func (p *provider) answer(r *http.Request, body []byte, h handler) (a answer, silent bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	switch {
	case p.outage.Mode == outageSilent:
		return answer{}, true
	case p.outage.Mode == outageAnswer:
		return answer{status: p.outage.Status, body: raw(p.outage.Body)}, false
	case p.shop.Credentials == nil || !p.known(r):
		return p.stranger, false
	case len(body) > 0 && !p.reads(r):
		return answer{status: http.StatusUnsupportedMediaType}, false
	}
	return h(r, body), false
}

func (p *provider) reads(r *http.Request) bool {
	kind, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	return err == nil && kind == p.takes
}

// descriptionMax is how many characters of a description Cardlink, Platega and RollyPay take.
const descriptionMax = 255

// tooLong tells whether a text has more than most characters.
func tooLong(text string, most int) bool { return utf8.RuneCountInString(text) > most }

// create opens a bill for a request to the API.
func (p *provider) create(order, amount, currency string) *bill {
	return p.bills.add(bill{ID: p.newID(), Order: order, Status: p.words.open, Amount: amount, Currency: currency, Changed: p.now()})
}

// shorten bounds what a request puts into the log.
func shorten(s string) string {
	const most = 200
	if len(s) > most {
		return s[:most] + "…"
	}
	return s
}
