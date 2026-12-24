package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
)

// controlMax bounds a call of the control port: the products of a shop are the longest.
const controlMax = 1 << 20

// refusal is an error the control port answers with.
type refusal struct {
	status int
	text   string
}

func (r *refusal) Error() string { return r.text }

func refuse(status int, text string) error { return &refusal{status: status, text: text} }

var errNoBill = refuse(http.StatusNotFound, "no such bill")

// call is one call of the control port.
type call func(p *provider, r *http.Request, body []byte) (any, error)

func (f *fleet) control() http.Handler {
	mux := http.NewServeMux()
	for pattern, c := range map[string]call{
		"PUT /{provider}/account":              setAccount,
		"PUT /{provider}/outage":               setOutage,
		"GET /{provider}/bills":                listBills,
		"GET /{provider}/bills/{bill}":         getBill,
		"POST /{provider}/bills/{bill}/{how}":  changeBill,
		"POST /{provider}/bills/{bill}/notify": sendNotice,
	} {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			serveControl(w, r, f.named(r.PathValue("provider")), c)
		})
	}
	for _, p := range f.providers {
		for pattern, own := range p.controls {
			mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
				serveControl(w, r, p, func(p *provider, _ *http.Request, body []byte) (any, error) {
					p.mu.Lock()
					defer p.mu.Unlock()
					return own(body)
				})
			})
		}
	}
	return mux
}

func serveControl(w http.ResponseWriter, r *http.Request, p *provider, c call) {
	if p == nil {
		answer{status: http.StatusNotFound, body: object{"error": "no such provider"}}.write(w)
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, controlMax))
	if err != nil {
		answer{status: http.StatusRequestEntityTooLarge, body: object{"error": "the body is too long"}}.write(w)
		return
	}
	result, err := c(p, r, body)
	if err == nil {
		ok(result).write(w)
		return
	}
	status := http.StatusInternalServerError
	var refused *refusal
	if errors.As(err, &refused) {
		status = refused.status
	}
	answer{status: status, body: object{"error": err.Error()}}.write(w)
}

// parse reads the body of a call. No body is an empty object, and a field nobody reads is a mistake
// of the stand.
func parse(body []byte, into any) error {
	if len(bytes.TrimSpace(body)) == 0 {
		return nil
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	if err := dec.Decode(into); err != nil {
		return refuse(http.StatusBadRequest, "the body: "+err.Error())
	}
	return nil
}

func setAccount(p *provider, _ *http.Request, body []byte) (any, error) {
	var shop account
	if err := parse(body, &shop); err != nil {
		return nil, err
	}
	if err := shop.check(p.needs); err != nil {
		return nil, err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.shop = shop
	return object{}, nil
}

func setOutage(p *provider, _ *http.Request, body []byte) (any, error) {
	var o outage
	if err := parse(body, &o); err != nil {
		return nil, err
	}
	if err := o.check(); err != nil {
		return nil, err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.outage = o
	return object{}, nil
}

func listBills(p *provider, _ *http.Request, _ []byte) (any, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.bills.copies(), nil
}

func getBill(p *provider, r *http.Request, _ []byte) (any, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	b := p.bills.byID[r.PathValue("bill")]
	if b == nil {
		return nil, errNoBill
	}
	return *b, nil
}

func changeBill(p *provider, r *http.Request, body []byte) (any, error) {
	how := r.PathValue("how")
	var by payment
	if how == "pay" {
		if err := parse(body, &by); err != nil {
			return nil, err
		}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	b := p.bills.byID[r.PathValue("bill")]
	if b == nil {
		return nil, errNoBill
	}
	var err error
	switch how {
	case "pay":
		err = b.pay(p.words, by, p.now())
	case "cancel":
		err = b.cancel(p.words, p.now())
	case "refund":
		err = b.refund(p.words, p.now())
	default:
		err = refuse(http.StatusNotFound, "a bill takes pay, cancel, refund and notify")
	}
	if err != nil {
		return nil, err
	}
	return *b, nil
}

func sendNotice(p *provider, r *http.Request, body []byte) (any, error) {
	var how struct {
		Forged bool `json:"forged"`
	}
	if err := parse(body, &how); err != nil {
		return nil, err
	}
	status, err := p.notify(r.Context(), r.PathValue("bill"), how.Forged)
	if err != nil {
		return nil, err
	}
	return object{"status": status}, nil
}
