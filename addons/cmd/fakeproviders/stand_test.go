package main

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"io"
	"log/slog"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"
)

// stand is the process as a stand runs it: HTTPS at the names of the providers, and the control port.
type stand struct {
	t       *testing.T
	fleet   *fleet
	control http.Handler
	client  *http.Client
	log     *journal
}

// journal is a log to read while the servers write it.
type journal struct {
	mu   sync.Mutex
	text bytes.Buffer
}

func (j *journal) Write(p []byte) (int, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.text.Write(p)
}

func (j *journal) String() string {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.text.String()
}

func newStand(t *testing.T, yooKassaFrom netip.Addr) *stand {
	t.Helper()
	s := &stand{t: t, log: &journal{}}
	log := slog.New(slog.NewTextHandler(s.log, nil))
	s.fleet = newFleet(log, yooKassaFrom)
	s.control = s.fleet.control()
	cert, roots := standCertificate(t, s.fleet.hosts()...)
	config, err := s.fleet.tlsConfig(cert)
	if err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := newServer("", s.fleet, log)
	srv.TLSConfig = config
	go func() { _ = srv.ServeTLS(listener, "", "") }()
	// What /etc/hosts or the DNS of a stand does: every name is this process.
	dial := func(ctx context.Context, network, _ string) (net.Conn, error) {
		return new(net.Dialer).DialContext(ctx, network, listener.Addr().String())
	}
	transport := &http.Transport{DialContext: dial, TLSClientConfig: &tls.Config{RootCAs: roots}}
	s.client = &http.Client{Transport: transport, Timeout: 10 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	t.Cleanup(func() {
		transport.CloseIdleConnections()
		_ = srv.Close()
	})
	return s
}

// standCertificate is one for the names, of a CA of its own.
func standCertificate(t *testing.T, names ...string) (tls.Certificate, *x509.CertPool) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "stand"}, DNSNames: names,
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), IsCA: true, BasicConstraintsValid: true}
	der, err := x509.CreateCertificate(rand.Reader, template, template, key.Public(), key)
	if err != nil {
		t.Fatal(err)
	}
	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	roots.AddCert(leaf)
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key, Leaf: leaf}, roots
}

// call calls the control port and gives the status and the body.
func (s *stand) call(method, path string, body any) (int, []byte) {
	s.t.Helper()
	encoded, err := json.Marshal(body)
	if err != nil {
		s.t.Fatal(err)
	}
	w := httptest.NewRecorder()
	s.control.ServeHTTP(w, httptest.NewRequest(method, path, bytes.NewReader(encoded)))
	return w.Code, w.Body.Bytes()
}

// must calls the control port and reads the answer to a call that has to work.
func (s *stand) must(method, path string, body, into any) {
	s.t.Helper()
	status, answered := s.call(method, path, body)
	if status != http.StatusOK {
		s.t.Fatalf("%s %s: %d %s", method, path, status, answered)
	}
	if into != nil {
		if err := json.Unmarshal(answered, into); err != nil {
			s.t.Fatalf("%s %s: %v", method, path, err)
		}
	}
}

// ask sends a request to a provider at its own address.
func (s *stand) ask(method, url string, headers map[string]string, body string) (int, []byte, error) {
	s.t.Helper()
	r, err := http.NewRequest(method, url, strings.NewReader(body))
	if err != nil {
		s.t.Fatal(err)
	}
	for name, value := range headers {
		r.Header.Set(name, value)
	}
	resp, err := s.client.Do(r)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	answered, err := io.ReadAll(resp.Body)
	return resp.StatusCode, answered, err
}
