package providertest

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
)

// codeBadSettings is v1's word for settings that do not fit the form. In v3 the panel keeps them out,
// so an adapter that is given them all the same may refuse them by any code.
const codeBadSettings = "bad_settings"

// Replay plays every golden of dir, without its folders, against an adapter: each file is a test on a
// panel and a run of its own.
func Replay(t *testing.T, manifest []byte, dir string, run Run) {
	t.Helper()
	ReplayBut(t, manifest, dir, run, nil)
}

// ReplayBut is Replay for an adapter that departs from its v1 on purpose: instead has what the goldens
// it names are to come to, in place of the answer of v1.
func ReplayBut(t *testing.T, manifest []byte, dir string, run Run, instead map[string]V1Answer) {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(dir, "*.json"))
	if err != nil || len(files) == 0 {
		t.Fatalf("providertest: no goldens in %s (%v)", dir, err)
	}
	for name := range instead {
		if !slices.Contains(files, filepath.Join(dir, name+".json")) {
			t.Errorf("providertest: no golden %s in %s to depart from", name, dir)
		}
	}
	for _, file := range files {
		name := strings.TrimSuffix(filepath.Base(file), ".json")
		t.Run(name, func(t *testing.T) {
			goldens, err := LoadGoldens(file)
			if err != nil {
				t.Fatal(err)
			}
			if answer, departs := instead[name]; departs {
				goldens[len(goldens)-1].V1 = answer
			}
			Play(t, manifest, goldens, run)
		})
	}
}

// Play plays goldens in their order on one panel and one run of the adapter. Of each it holds the
// adapter to the requests to the provider, byte for byte, and to what came of the call: the same result,
// the same code of a failure, with retry where v1 answered 5xx.
func Play(t testing.TB, manifest []byte, goldens []Golden, run Run) {
	t.Helper()
	if len(goldens) == 0 {
		t.Fatal("providertest: no goldens")
	}
	provider := &script{}
	first := goldens[0]
	p := New(t, Config{Manifest: manifest, Settings: first.Settings, Secrets: first.Secrets, Provider: provider})
	p.Start(run)
	for i, g := range goldens {
		if i > 0 && !(maps.Equal(g.Secrets, goldens[i-1].Secrets) && sameJSON(g.Settings, goldens[i-1].Settings)) {
			p.Save(g.Settings, g.Secrets)
		}
		provider.load(g)
		result, err := p.play(t, g)
		if err := g.V1.sameOutcome(g.kind(), result, err); err != nil {
			t.Errorf("%s: %v", g.Name, err)
		}
		if err := provider.finish(); err != nil {
			t.Errorf("%s: %v", g.Name, err)
		}
	}
}

func (g *Golden) kind() string { return "payment." + g.Op }

func (p *Panel) play(t testing.TB, g Golden) (json.RawMessage, error) {
	t.Helper()
	if g.Op == "webhook" {
		var n struct {
			RemoteIP string      `json:"remote_ip"`
			Headers  http.Header `json:"headers"`
			Body     []byte      `json:"body"`
		}
		if err := json.Unmarshal(g.Body, &n); err != nil {
			t.Fatalf("%s: the notification: %v", g.Name, err)
		}
		return p.Notify(t.Context(), Notification{RemoteIP: n.RemoteIP, Header: n.Headers, Body: n.Body})
	}
	body, err := g.item(p.manifest.Contributes.Payment.Currencies[0])
	if err != nil {
		t.Fatalf("%s: %v", g.Name, err)
	}
	return p.Do(t.Context(), g.kind(), body)
}

// item is the body of the item for Body. What v1 was not told or took for empty, the panel always sends;
// currency is for a refund, of which v1 had the sum alone.
func (g *Golden) item(currency string) (map[string]any, error) {
	body := map[string]any{}
	dec := json.NewDecoder(bytes.NewReader(g.Body))
	dec.UseNumber() // a Telegram id and a sum stay whole
	if len(g.Body) > 0 {
		if err := dec.Decode(&body); err != nil {
			return nil, fmt.Errorf("the body: %w", err)
		}
	}
	fallback := map[string]any{}
	switch g.Op {
	case "invoice":
		fallback = map[string]any{"description": "", "return_url": "", "webhook_url": "", "amount": 0}
	case "refund":
		fallback = map[string]any{"idempotency_key": "mikan-refund-1", "amount": 0}
	}
	for name, value := range fallback {
		if _, given := body[name]; !given {
			body[name] = value
		}
	}
	if minor, has := body["amount"]; has {
		if given, ok := body["currency"].(string); ok {
			currency = given
		}
		delete(body, "currency")
		body["amount"] = map[string]any{"minor": minor, "currency": currency, "exp": moneyExp}
	}
	return body, nil
}

// sameOutcome tells how the outcome of an item of v3 differs from the answer of v1.
func (a V1Answer) sameOutcome(kind string, result json.RawMessage, failure error) error {
	if a.Status == http.StatusOK {
		if failure != nil {
			return fmt.Errorf("v1 took it, and here: %w", failure)
		}
		return a.sameResult(kind, result)
	}
	var v1 struct {
		Code string `json:"code"`
	}
	if err := json.Unmarshal(a.Body, &v1); err != nil || v1.Code == "" {
		return fmt.Errorf("the answer of v1, %d, has no code", a.Status)
	}
	retry := a.Status >= http.StatusInternalServerError
	var f *Failure
	switch {
	case errors.As(failure, &f):
		if f.Retry != retry || f.Code != v1.Code && v1.Code != codeBadSettings {
			return fmt.Errorf("got %w, want %s (retry: %t)", f, v1.Code, retry)
		}
		return nil
	case failure != nil:
		return failure
	case kind != kindCheck || retry:
		return fmt.Errorf("got the result %s, want the failure %s (retry: %t)", result, v1.Code, retry)
	}
	return refusedCheck(result, v1.Code)
}

// refusedCheck wants the result of a check to be a refusal with a problem of code.
func refusedCheck(result json.RawMessage, code string) error {
	var r struct {
		OK       bool      `json:"ok"`
		Problems []Problem `json:"problems"`
	}
	if err := json.Unmarshal(result, &r); err != nil {
		return err
	}
	has := func(p Problem) bool { return p.Code == code || code == codeBadSettings }
	if r.OK || !slices.ContainsFunc(r.Problems, has) {
		return fmt.Errorf("got %s, want a problem %s", result, code)
	}
	return nil
}

// sameResult compares a result with the body v1 answered 200 with.
func (a V1Answer) sameResult(kind string, result json.RawMessage) error {
	var v1 struct {
		ExternalID string `json:"external_id"`
		PayURL     string `json:"pay_url"`
		Status     string `json:"status"`
		Amount     int64  `json:"amount"`
		Currency   string `json:"currency"`
	}
	var got struct {
		OK         bool   `json:"ok"`
		ExternalID string `json:"external_id"`
		PayURL     string `json:"pay_url"`
		Status     string `json:"status"`
		Amount     money  `json:"amount"`
	}
	if err := json.Unmarshal(a.Body, &v1); err != nil {
		return fmt.Errorf("the answer of v1: %w", err)
	}
	if err := json.Unmarshal(result, &got); err != nil {
		return err
	}
	same := true
	switch kind {
	case kindCheck:
		same = got.OK
	case kindInvoice:
		same = got.ExternalID == v1.ExternalID && got.PayURL == v1.PayURL
	case kindStatus:
		same = got.Status == v1.Status && got.Amount == money{v1.Amount, v1.Currency, moneyExp}
	case kindWebhook:
		same = got.ExternalID == v1.ExternalID
	}
	if !same {
		return fmt.Errorf("got %s, and v1 answered %s", result, a.Body)
	}
	return nil
}

func sameJSON(a, b any) bool {
	one, errOne := json.Marshal(a)
	other, errOther := json.Marshal(b)
	return errOne == nil && errOther == nil && bytes.Equal(one, other)
}

// script is the provider of a golden: it wants its requests in their order and gives their answers.
type script struct {
	mu     sync.Mutex
	golden Golden
	asked  int
	faults []error
}

func (s *script) load(g Golden) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.golden, s.asked, s.faults = g, 0, nil
}

// finish is what of the golden did not come about.
func (s *script) finish() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, e := range s.golden.Provider[min(s.asked, len(s.golden.Provider)):] {
		s.faults = append(s.faults, fmt.Errorf("the provider was not asked for %s %s", e.Method, e.URL))
	}
	return errors.Join(s.faults...)
}

var errBroken = errors.New("the connection broke")

func (s *script) RoundTrip(r *http.Request) (*http.Response, error) {
	var body []byte
	if r.Body != nil {
		var err error
		if body, err = io.ReadAll(r.Body); err != nil {
			return nil, err
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.asked++
	if s.asked > len(s.golden.Provider) {
		s.faults = append(s.faults, fmt.Errorf("the provider was asked for %s %s, and v1 did not", r.Method, r.URL))
		return nil, errBroken
	}
	want := s.golden.Provider[s.asked-1]
	if err := want.same(r, body, s.golden.Ignore); err != nil {
		s.faults = append(s.faults, fmt.Errorf("request %d to the provider: %w", s.asked, err))
	}
	if want.Answer.Status == 0 {
		return nil, errBroken
	}
	return want.Answer.response(r), nil
}

// same compares a request with the one of the golden.
func (e *Exchange) same(r *http.Request, body []byte, ignore []string) error {
	var faults []error
	if r.Method != e.Method || r.URL.String() != e.URL {
		faults = append(faults, fmt.Errorf("got %s %s, want %s %s", r.Method, r.URL, e.Method, e.URL))
	}
	got := r.Header.Clone()
	got.Del("Accept-Encoding") // the panel's own
	for _, name := range ignore {
		if got.Get(name) == "" {
			faults = append(faults, fmt.Errorf("there is no header %s", name))
		}
		got.Del(name)
	}
	want := http.Header{}
	for name, value := range e.Headers {
		want.Set(name, value)
	}
	if !maps.EqualFunc(got, want, slices.Equal) {
		faults = append(faults, fmt.Errorf("got the headers %v, want %v", got, want))
	}
	if string(body) != e.Body {
		faults = append(faults, fmt.Errorf("got the body\n%s\nwant\n%s", printable(body), e.Body))
	}
	return errors.Join(faults...)
}

func printable(body []byte) string {
	if json.Valid(body) || !bytes.ContainsFunc(body, func(r rune) bool { return r < ' ' && r != '\n' && r != '\t' && r != '\r' }) {
		return string(body)
	}
	return base64.StdEncoding.EncodeToString(body)
}

func (a ProviderAnswer) response(r *http.Request) *http.Response {
	header := http.Header{}
	for name, value := range a.Headers {
		header.Set(name, value)
	}
	return &http.Response{StatusCode: a.Status, Header: header, Body: io.NopCloser(strings.NewReader(a.Body)),
		ContentLength: int64(len(a.Body)), Proto: "HTTP/1.1", ProtoMajor: 1, ProtoMinor: 1, Request: r}
}
