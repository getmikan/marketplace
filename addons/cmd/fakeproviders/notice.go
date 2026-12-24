package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"time"
)

// noticeTimeout is longer than the panel waits for an adapter with a notification.
const noticeTimeout = 50 * time.Second

// notice is a notification of a provider.
type notice struct {
	header http.Header
	body   []byte
}

// newSender sends from a local address, from any when it is not set.
func newSender(from netip.Addr) *http.Client {
	dialer := &net.Dialer{Timeout: 10 * time.Second}
	if from.IsValid() {
		dialer.LocalAddr = net.TCPAddrFromAddrPort(netip.AddrPortFrom(from, 0))
	}
	return &http.Client{
		Timeout:       noticeTimeout,
		Transport:     &http.Transport{DialContext: dialer.DialContext, TLSHandshakeTimeout: 10 * time.Second, DisableKeepAlives: true},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

// anySender is of the notifications whose address says nothing.
var anySender = newSender(netip.Addr{})

// notify sends what the provider has to say about a bill and gives the status the panel answered
// with. The provider is not locked while it waits: the panel asks for the bill meanwhile.
func (p *provider) notify(ctx context.Context, id string, forged bool) (int, error) {
	n, to, err := p.noticeOf(id, forged)
	if err != nil {
		return 0, err
	}
	sender := anySender
	if p.sender != nil && !forged {
		sender = p.sender
	}
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, to, bytes.NewReader(n.body))
	if err != nil {
		return 0, refuse(http.StatusBadRequest, "notify_url cannot be asked")
	}
	r.Header = n.header
	resp, err := sender.Do(r)
	if err != nil {
		// The address has the panel's token for the provider in it, and url.Error has the address.
		var whole *url.Error
		if errors.As(err, &whole) {
			err = whole.Err
		}
		return 0, refuse(http.StatusBadGateway, "the notification was not taken: "+err.Error())
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, bodyMax))
	p.log.Info("notification", "bill", id, "forged", forged, "status", resp.StatusCode)
	return resp.StatusCode, nil
}

func (p *provider) noticeOf(id string, forged bool) (notice, string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	b := p.bills.byID[id]
	shop := p.shop
	switch {
	case b == nil:
		return notice{}, "", errNoBill
	case shop.NotifyURL == "":
		return notice{}, "", refuse(http.StatusConflict, "the account has no notify_url")
	case forged && p.signer == "" && p.sender == nil:
		return notice{}, "", refuse(http.StatusConflict, "nothing tells a forged notification from a true one without -yookassa-from")
	case forged && p.signer != "":
		shop = shop.forged(p.signer)
	}
	n, sent := p.notice(shop, *b)
	if !sent {
		return notice{}, "", refuse(http.StatusConflict, "the provider sends nothing about a bill that is "+b.Status)
	}
	return n, shop.NotifyURL, nil
}
