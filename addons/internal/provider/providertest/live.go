package providertest

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
)

const (
	// liveFile names the file with the keys: on a command line they would stay in its history.
	liveFile = "MIKAN_LIVE_FILE"
	// liveAmount is over the least sum of the providers, in hundredths.
	liveAmount = 10000
)

// liveSetup is the file of a live run: what the admin would enter, and the fields of payment.invoice
// that are to be other than usual, such as {"tg_id": 100200300} or another amount.
type liveSetup struct {
	Settings map[string]any    `json:"settings"`
	Secrets  map[string]string `json:"secrets"`
	Invoice  map[string]any    `json:"invoice"`
}

// Live asks the provider itself: it checks the keys, opens an invoice nobody pays and asks for its
// status. The settings and the keys are in the file MIKAN_LIVE_FILE names, outside of the repository;
// without it the test is skipped. It prints the host of the page of payment, which has to be in
// checkout_hosts, and neither a key nor an address.
func Live(t *testing.T, manifest []byte, run Run) {
	t.Helper()
	file := os.Getenv(liveFile)
	if file == "" {
		t.Skip(liveFile + " is not set")
	}
	setup, err := readLiveSetup(file)
	if err != nil {
		t.Fatal(err)
	}
	p := setup.panel(t, manifest, network())
	p.Start(run)
	host, err := setup.play(t.Context(), p)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("the page of payment is on %s", host)
}

// readLiveSetup reads the file. No error quotes it.
func readLiveSetup(file string) (*liveSetup, error) {
	raw, err := os.ReadFile(file)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", liveFile, err)
	}
	dec := json.NewDecoder(bytes.NewReader(bytes.TrimPrefix(raw, []byte("\ufeff")))) // Windows PowerShell writes one
	dec.DisallowUnknownFields()
	setup := &liveSetup{}
	if dec.Decode(setup) != nil {
		return nil, errors.New("the file of " + liveFile + ` is not {"settings": {…}, "secrets": {…}, "invoice": {…}}`)
	}
	return setup, nil
}

func (s *liveSetup) panel(t testing.TB, manifest []byte, provider http.RoundTripper) *Panel {
	p := New(t, Config{Manifest: manifest, Settings: s.Settings, Secrets: s.Secrets, Provider: told{t, provider}})
	p.quiet = true // the journal may name what the test must not print
	return p
}

// play gives the host of the page of payment.
func (s *liveSetup) play(ctx context.Context, p *Panel) (string, error) {
	result, err := p.Do(ctx, kindCheck, nil)
	if err != nil {
		return "", fmt.Errorf("the check of the keys: %w", err)
	}
	if err := passedCheck(result); err != nil {
		return "", err
	}
	order := s.order(p.manifest.Contributes.Payment.Currencies[0], time.Now().Unix())
	result, err = p.Do(ctx, kindInvoice, order)
	if err != nil {
		return "", fmt.Errorf("the invoice: %w", err)
	}
	var invoice struct {
		ExternalID string `json:"external_id"`
		PayURL     string `json:"pay_url"`
	}
	if err := json.Unmarshal(result, &invoice); err != nil {
		return "", errors.New("the invoice is not read")
	}
	u, err := url.Parse(invoice.PayURL)
	if err != nil {
		return "", errors.New("the address of the page of payment is not read")
	}
	return u.Hostname(), s.pending(ctx, p, invoice.ExternalID, order["amount"])
}

// passedCheck names the fields at fault, and not what is said of them.
func passedCheck(result json.RawMessage) error {
	var check struct {
		OK       bool      `json:"ok"`
		Problems []Problem `json:"problems"`
	}
	if err := json.Unmarshal(result, &check); err != nil {
		return errors.New("the check of the keys is not read")
	}
	if check.OK {
		return nil
	}
	var at []string
	for _, problem := range check.Problems {
		at = append(at, problem.Field+": "+problem.Code)
	}
	return fmt.Errorf("the provider does not take the settings (%s)", strings.Join(at, ", "))
}

// order is an invoice with the fields of the file over the usual ones.
func (s *liveSetup) order(currency string, id int64) map[string]any {
	order := map[string]any{"payment_id": id, "idempotency_key": "mikan-live-" + strconv.FormatInt(id, 10),
		"amount": money{liveAmount, currency, moneyExp}, "description": "mikan: a check of the adapter",
		"return_url": "https://t.me", "webhook_url": "https://example.com/mikan-live"}
	maps.Copy(order, s.Invoice)
	return order
}

// pending wants the invoice just opened to wait for its amount.
func (s *liveSetup) pending(ctx context.Context, p *Panel, externalID string, amount any) error {
	result, err := p.Do(ctx, kindStatus, map[string]any{"external_id": externalID})
	if err != nil {
		return fmt.Errorf("the status: %w", err)
	}
	var status struct {
		Status string `json:"status"`
		Amount any    `json:"amount"`
	}
	if err := json.Unmarshal(result, &status); err != nil {
		return errors.New("the status is not read")
	}
	if status.Status != "pending" || !sameValue(status.Amount, amount) {
		return fmt.Errorf("a new invoice is %s for %v, want it pending for %v", status.Status, status.Amount, amount)
	}
	return nil
}

// sameValue compares what is the same JSON whatever the order of its fields.
func sameValue(a, b any) bool {
	raw, err := json.Marshal(b)
	if err != nil {
		return false
	}
	var again any
	return json.Unmarshal(raw, &again) == nil && sameJSON(a, again)
}

// network goes out as the panel does: by HTTP/1.1, over a connection of its own for each request.
func network() http.RoundTripper {
	return &http.Transport{Proxy: http.ProxyFromEnvironment, DisableKeepAlives: true, DisableCompression: true,
		TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12}, TLSNextProto: map[string]func(string, *tls.Conn) http.RoundTripper{}}
}

// told has the test say what the provider answered, which is all there is to go by when a run fails.
type told struct {
	t    testing.TB
	next http.RoundTripper
}

func (n told) RoundTrip(r *http.Request) (*http.Response, error) {
	resp, err := n.next.RoundTrip(r)
	if err != nil {
		n.t.Logf("%s %s: no answer", r.Method, r.URL.Hostname()) // the error may name the whole address
		return nil, err
	}
	n.t.Logf("%s %s: %d", r.Method, r.URL.Hostname(), resp.StatusCode)
	return resp, nil
}
