package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/getmikan/marketplace/internal/adapter"
	"github.com/getmikan/marketplace/internal/catalog"
)

// The recorder of the goldens: what this adapter asks its provider and answers the panel, kept in
// addons/payments/<id>/testdata/v1 for the adapter of protocol v3 to be held to. The scenarios are in
// golden_test.go. This file is the same in every adapter: a shared package would be an input of the
// images, and a change of it would ask for a new version of each.
//
//	go test ./payments/... -run TestGolden -update
var update = flag.Bool("update", false, "write the goldens instead of comparing with them")

// golden is one file. Its step is what is compared; before are the steps that led to it, in order, on
// the same run of the adapter. The body of a step is that of the item payment.<op> of protocol v3,
// without settings and secrets, which are the same in every item of the file.
type golden struct {
	Name     string            `json:"name"`
	Settings map[string]any    `json:"settings"`
	Secrets  map[string]string `json:"secrets"` // invented, by the name of the secret
	// Ignore are headers of the requests that are new each time: present, with any value.
	Ignore []string     `json:"ignore,omitempty"`
	Before []goldenStep `json:"before,omitempty"`
	goldenStep
}

type goldenStep struct {
	// Wait is how long passed since the step before, or since the start of the adapter.
	Wait     string         `json:"wait,omitempty"`
	Op       string         `json:"op"` // check, invoice, status, webhook or refund
	Body     map[string]any `json:"body"`
	Provider []exchange     `json:"provider"` // in order; empty: the provider is not asked
	V1       v1Answer       `json:"v1"`
}

type exchange struct {
	Method  string            `json:"method"`
	URL     string            `json:"url"`
	Headers map[string]string `json:"headers"` // all the adapter sets, names as net/http writes them
	Body    string            `json:"body"`
	Answer  answer            `json:"answer"`
}

// answer is the provider's. Status 0: no answer, the connection failed.
type answer struct {
	Status  int               `json:"status"`
	Headers map[string]string `json:"headers"`
	Body    string            `json:"body"`
}

type v1Answer struct {
	Status int             `json:"status"`
	Body   json.RawMessage `json:"body"`
}

type scenario struct {
	name     string
	settings map[string]any    // nil: goldenSettings
	secrets  map[string]string // nil: goldenSecrets
	before   []step
	step
}

type step struct {
	wait    time.Duration
	op      string
	body    map[string]any
	answers []answer // one for each request the adapter is to make
}

// money is an amount as the items of protocol v3 write it.
type money struct {
	Minor    int64  `json:"minor"`
	Currency string `json:"currency"`
	Exp      int    `json:"exp"`
}

func reply(status int, body string) answer {
	contentType := "application/json"
	if strings.HasPrefix(body, "<") {
		contentType = "text/html"
	}
	return answer{Status: status, Headers: map[string]string{"Content-Type": contentType}, Body: body}
}

func unreachable() answer { return answer{Headers: map[string]string{}} }

// each is s with every one of last as the provider's last answer, named by it.
func each(name string, s step, last ...answer) []scenario {
	var all []scenario
	for _, a := range last {
		one := s
		one.answers = append(slices.Clone(s.answers), a)
		suffix := "_http_" + strconv.Itoa(a.Status)
		switch a.Status {
		case 0:
			suffix = "_unreachable"
		case http.StatusOK:
			suffix = "_not_json"
		}
		all = append(all, scenario{name: name + suffix, step: one})
	}
	return all
}

// with is a copy of m with the pairs of name and value in kv; a nil value takes the name out.
func with(m map[string]any, kv ...any) map[string]any {
	m = maps.Clone(m)
	for i := 0; i < len(kv); i += 2 {
		if kv[i+1] == nil {
			delete(m, kv[i].(string))
			continue
		}
		m[kv[i].(string)] = kv[i+1]
	}
	return m
}

func TestGolden(t *testing.T) {
	recorded := map[string]bool{}
	for _, s := range goldenScenarios() {
		if recorded[s.name+".json"] {
			t.Fatalf("two scenarios are named %s", s.name)
		}
		recorded[s.name+".json"] = true
		t.Run(s.name, func(t *testing.T) { compareGolden(t, record(t, s)) })
	}
	for _, path := range goldenFiles(t) {
		if recorded[filepath.Base(path)] {
			continue
		}
		if !*update {
			t.Errorf("%s has no scenario", path)
		} else if err := os.Remove(path); err != nil {
			t.Error(err)
		}
	}
}

// Every code the adapter's README names is in a golden: "<id>_<…>" stands for any code so begun.
func TestGoldenCodes(t *testing.T) {
	readme, err := os.ReadFile("README.md")
	if err != nil {
		t.Fatal(err)
	}
	var recorded []string
	for _, path := range goldenFiles(t) {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var g struct {
			V1 struct{ Body struct{ Code string } }
		}
		if err := json.Unmarshal(raw, &g); err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		recorded = append(recorded, g.V1.Body.Code)
	}
	named := regexp.MustCompile("`(bad_[a-z]+|not_found|provider_unavailable|"+goldenManifest(t).ID+"_[^`]+)`").FindAllSubmatch(readme, -1)
	if len(named) == 0 {
		t.Fatal("README.md names no code")
	}
	for _, m := range named {
		code, rest, open := strings.Cut(string(m[1]), "<")
		if !slices.ContainsFunc(recorded, func(c string) bool {
			return c == code || open && rest != "" && strings.HasPrefix(c, code) && c != code
		}) {
			t.Errorf("no golden answers %s", m[1])
		}
	}
}

func TestGoldenRecorderIsTheSame(t *testing.T) {
	own, err := os.ReadFile("recorder_test.go")
	if err != nil {
		t.Fatal(err)
	}
	others, _ := filepath.Glob("../*/recorder_test.go")
	for _, path := range others {
		if other, err := os.ReadFile(path); err != nil || !bytes.Equal(own, other) {
			t.Errorf("%s differs from this adapter's (%v)", path, err)
		}
	}
}

func goldenManifest(t *testing.T) catalog.Manifest {
	t.Helper()
	m, err := catalog.ParseManifest(manifestJSON)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func goldenDir(t *testing.T) string {
	return filepath.Join("..", "..", "addons", "payments", goldenManifest(t).ID, "testdata", "v1")
}

func goldenFiles(t *testing.T) []string {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join(goldenDir(t), "*.json"))
	if err != nil {
		t.Fatal(err)
	}
	return paths
}

func compareGolden(t *testing.T, g golden) {
	t.Helper()
	var got bytes.Buffer
	enc := json.NewEncoder(&got)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(g); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(goldenDir(t), g.Name+".json")
	if *update {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, got.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got.Bytes(), want) {
		t.Errorf("%s: the adapter does something else now\n got %s\nwant %s", path, got.Bytes(), want)
	}
}

// record runs s on an adapter that has just started.
func record(t *testing.T, s scenario) golden {
	t.Helper()
	g := golden{Name: s.name, Settings: s.settings, Secrets: s.secrets, Ignore: goldenIgnore}
	if g.Settings == nil {
		g.Settings = goldenSettings
	}
	if g.Secrets == nil {
		g.Secrets = goldenSecrets
	}
	now := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
	provider := &scriptedProvider{t: t}
	logs := &bytes.Buffer{}
	log := slog.New(slog.NewTextHandler(logs, nil))
	p := goldenProvider(goldenManifest(t), &http.Client{Transport: provider, Timeout: adapter.ProviderTimeout}, log, func() time.Time { return now })
	h, err := adapter.NewHandler(p, token, log)
	if err != nil {
		t.Fatal(err)
	}
	var done []goldenStep
	for _, st := range append(slices.Clone(s.before), s.step) {
		now = now.Add(st.wait)
		done = append(done, provider.run(h, g, st))
	}
	g.Before, g.goldenStep = done[:len(done)-1], done[len(done)-1]
	for name, value := range g.Secrets {
		if strings.Contains(logs.String(), value) {
			t.Errorf("the value of %s is in the log", name)
		}
	}
	return g
}

// scriptedProvider is the provider: it notes what it is asked and gives the answers of the step.
type scriptedProvider struct {
	t       *testing.T
	answers []answer
	asked   []exchange
}

func (p *scriptedProvider) run(h http.Handler, g golden, s step) goldenStep {
	p.t.Helper()
	p.answers, p.asked = s.answers, []exchange{}
	path := map[string]string{"check": "/v1/check", "invoice": "/v1/invoices", "status": "/v1/status", "webhook": "/v1/webhook", "refund": "/v1/refund"}[s.op]
	raw, err := json.Marshal(v1Request(g, s))
	if err != nil {
		p.t.Fatal(err)
	}
	r := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(raw))
	r.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if len(p.answers) != 0 {
		p.t.Errorf("%s: the provider was not asked for %d of its answers", s.op, len(p.answers))
	}
	for name, value := range g.Secrets {
		if strings.Contains(w.Body.String(), value) {
			p.t.Errorf("%s: the value of %s is in the answer to the panel", s.op, name)
		}
	}
	done := goldenStep{Op: s.op, Body: s.body, Provider: p.asked, V1: v1Answer{Status: w.Code, Body: w.Body.Bytes()}}
	if s.wait != 0 {
		done.Wait = s.wait.String()
	}
	return done
}

func (p *scriptedProvider) RoundTrip(r *http.Request) (*http.Response, error) {
	asked := exchange{Method: r.Method, URL: r.URL.String(), Headers: map[string]string{}}
	for name, values := range r.Header {
		if len(values) != 1 || values[0] == "" {
			p.t.Errorf("header %s has the values %q", name, values)
		}
		if !slices.Contains(goldenIgnore, name) {
			asked.Headers[name] = values[0]
		}
	}
	for _, name := range goldenIgnore {
		if r.Header.Get(name) == "" {
			p.t.Errorf("no header %s", name)
		}
	}
	if r.Body != nil {
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			return nil, err
		}
		asked.Body = string(raw)
	}
	if len(p.answers) == 0 {
		p.t.Errorf("a request without an answer: %s %s", r.Method, r.URL)
		return nil, errors.New("no answer in the scenario")
	}
	asked.Answer, p.answers = p.answers[0], p.answers[1:]
	p.asked = append(p.asked, asked)
	if asked.Answer.Status == 0 {
		return nil, errors.New("connection refused")
	}
	w := httptest.NewRecorder()
	for name, value := range asked.Answer.Headers {
		w.Header().Set(name, value)
	}
	w.WriteHeader(asked.Answer.Status)
	_, _ = w.WriteString(asked.Answer.Body)
	return w.Result(), nil
}

// v1Request is the request of protocol v1 that asks what the item of protocol v3 does.
func v1Request(g golden, s step) map[string]any {
	settings := maps.Clone(g.Settings)
	for name, value := range g.Secrets {
		settings[name] = value
	}
	req := with(s.body, "settings", settings)
	if amount, ok := req["amount"].(money); ok {
		req["amount"], req["currency"] = amount.Minor, amount.Currency
	}
	if s.op == "webhook" {
		req["body"] = req["body_base64"]
		headers := maps.Clone(req["headers"].(map[string][]string))
		for header, secret := range req["secret_headers"].(map[string]string) {
			headers[header] = []string{g.Secrets[secret]}
		}
		req["headers"] = headers
	}
	return req
}

// notification is the body of a webhook item; signed headers come as the provider writes their values.
func notification(ip, body string, headers map[string][]string, secretHeaders map[string]string) map[string]any {
	if headers == nil {
		headers = map[string][]string{}
	}
	if secretHeaders == nil {
		secretHeaders = map[string]string{}
	}
	return map[string]any{"remote_ip": ip, "headers": headers, "secret_headers": secretHeaders, "body_base64": []byte(body)}
}
