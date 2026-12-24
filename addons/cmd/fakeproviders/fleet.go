package main

import (
	"crypto/tls"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"strings"
)

// fleet is every provider, by the host its API is at.
type fleet struct {
	providers []*provider
	byHost    map[string]*provider
}

func newFleet(log *slog.Logger, yooKassaFrom netip.Addr) *fleet {
	f := &fleet{byHost: map[string]*provider{}, providers: []*provider{
		newCardlink(), newCryptoBot("cryptobot", "pay.crypt.bot"), newCryptoBot("cryptobot-testnet", "testnet-pay.crypt.bot"),
		newPlatega(), newRollyPay(), newTribute(), newYooKassa(yooKassaFrom),
	}}
	for _, p := range f.providers {
		p.open(log)
		f.byHost[p.host] = p
	}
	return f
}

func (f *fleet) hosts() []string {
	hosts := make([]string, 0, len(f.providers))
	for _, p := range f.providers {
		hosts = append(hosts, p.host)
	}
	return hosts
}

func (f *fleet) named(name string) *provider {
	for _, p := range f.providers {
		if p.name == name {
			return p
		}
	}
	return nil
}

// tlsConfig refuses a certificate that lacks a name: its provider would look unreachable.
func (f *fleet) tlsConfig(cert tls.Certificate) (*tls.Config, error) {
	for _, host := range f.hosts() {
		if err := cert.Leaf.VerifyHostname(host); err != nil {
			return nil, fmt.Errorf("the certificate is not for %s: %w", host, err)
		}
	}
	return &tls.Config{MinVersion: tls.VersionTLS12, GetCertificate: func(hello *tls.ClientHelloInfo) (*tls.Certificate, error) {
		if f.byHost[strings.ToLower(hello.ServerName)] == nil {
			return nil, fmt.Errorf("no provider at %q", hello.ServerName)
		}
		return &cert, nil
	}}, nil
}

// ServeHTTP goes by the name of the handshake, and Host has to agree with it.
func (f *fleet) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	host := r.Host
	if name, _, err := net.SplitHostPort(host); err == nil {
		host = name
	}
	if r.TLS == nil || !strings.EqualFold(host, r.TLS.ServerName) {
		w.WriteHeader(http.StatusMisdirectedRequest)
		return
	}
	f.byHost[strings.ToLower(host)].ServeHTTP(w, r)
}
