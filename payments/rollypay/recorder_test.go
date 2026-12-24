package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"io/fs"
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

// golden is one call, in the form addons/internal/provider/providertest reads (golden.go): a file has
// one, or a list of them, played in order on the same run of the adapter.
type golden struct {
	Name     string            `json:"name"`
	Op       string            `json:"op"` // check, invoice, status, webhook or refund
	Settings map[string]any    `json:"settings"`
	Secrets  map[string]string `json:"secrets"` // invented, by the name of the setting
	Body     map[string]any    `json:"body"`    // of the request to the adapter, without the settings
	Provider []exchange        `json:"provider"`
	Ignore   []string          `json:"ignore,omitempty"`
	V1       v1Answer          `json:"v1"`
}

type exchange struct {
	Method  string            `json:"method"`
	URL     string            `json:"url"`
	Headers map[string]string `json:"headers,omitempty"` // those the adapter sets
	Body    string            `json:"body,omitempty"`
	Answer  answer            `json:"answer"`
}

// answer is the provider's. Status 0: no answer, the connection failed.
type answer struct {
	Status  int               `json:"status"`
	Headers map[string]string `json:"headers,omitempty"`
	Body    string            `json:"body,omitempty"`
}

type v1Answer struct {
	Status int             `json:"status"`
	Body   json.RawMessage `json:"body"`
}

// scenario is a file. A name with a directory in it is of a run with an uptime of its own: a golden
// says nothing of the time, so what depends on it is kept apart.
type scenario struct {
	name     string
	settings map[string]any    // nil: goldenSettings
	secrets  map[string]string // nil: goldenSecrets
	uptime   time.Duration     // since the start of the adapter
	before   []step            // what led to the step
	step
}

type step struct {
	op      string
	body    map[string]any
	answers []answer // one for each request the adapter is to make
}

func reply(status int, body string) answer {
	contentType := "application/json"
	if strings.HasPrefix(body, "<") {
		contentType = "text/html"
	}
	return answer{Status: status, Headers: map[string]string{"Content-Type": contentType}, Body: body}
}

// unreachable is no answer: the connection failed.
func unreachable() answer { return answer{} }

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

// with is a copy of m with the pairs of name and value in kv.
func with(m map[string]any, kv ...any) map[string]any {
	m = maps.Clone(m)
	for i := 0; i < len(kv); i += 2 {
		m[kv[i].(string)] = kv[i+1]
	}
	return m
}

func TestGolden(t *testing.T) {
	recorded := map[string]bool{}
	for _, s := range goldenScenarios() {
		path := filepath.Join(goldenDir(t), filepath.FromSlash(s.name)+".json")
		if recorded[path] {
			t.Fatalf("two scenarios are named %s", s.name)
		}
		recorded[path] = true
		t.Run(s.name, func(t *testing.T) { compareGolden(t, path, record(t, s)) })
	}
	for _, path := range goldenFiles(t) {
		if recorded[path] {
			continue
		}
		if !*update {
			t.Errorf("%s has no scenario", path)
		} else if err := os.Remove(path); err != nil {
			t.Error(err)
		}
	}
}

// codeRecorded finds the codes of the answers of v1: in the bodies of the provider the quotes are escaped.
var codeRecorded = regexp.MustCompile(`"code": "([a-z0-9_]+)"`)

// Every code the adapter's README names is in a golden: "<id>_<...>" stands for any code so begun.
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
		for _, m := range codeRecorded.FindAllSubmatch(raw, -1) {
			recorded = append(recorded, string(m[1]))
		}
	}
	named := regexp.MustCompile("`(bad_[a-z]+|not_found|provider_unavailable|"+goldenManifest(t).ID+"_[^`]+)`").FindAllSubmatch(readme, -1)
	if len(named) == 0 {
		t.Fatal("README.md names no code")
	}
	for _, m := range named {
		code, _, open := strings.Cut(string(m[1]), "<")
		if !slices.ContainsFunc(recorded, func(c string) bool { return c == code || open && strings.HasPrefix(c, code) }) {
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
	var paths []string
	err := filepath.WalkDir(goldenDir(t), func(path string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			paths = append(paths, path)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return paths
}

func compareGolden(t *testing.T, path string, calls []golden) {
	t.Helper()
	var file any = calls
	if len(calls) == 1 {
		file = calls[0]
	}
	var got bytes.Buffer
	enc := json.NewEncoder(&got)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(file); err != nil {
		t.Fatal(err)
	}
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

// record runs s on an adapter of its own.
func record(t *testing.T, s scenario) []golden {
	t.Helper()
	if s.settings == nil {
		s.settings = goldenSettings
	}
	if s.secrets == nil {
		s.secrets = goldenSecrets
	}
	now := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
	provider := &scriptedProvider{t: t, seen: map[string]bool{}}
	logs := &bytes.Buffer{}
	log := slog.New(slog.NewTextHandler(logs, nil))
	p := goldenProvider(goldenManifest(t), &http.Client{Transport: provider, Timeout: adapter.ProviderTimeout}, log, func() time.Time { return now })
	h, err := adapter.NewHandler(p, token, log)
	if err != nil {
		t.Fatal(err)
	}
	now = now.Add(s.uptime)
	var calls []golden
	for i, st := range append(slices.Clone(s.before), s.step) {
		call := provider.run(h, s, st)
		if len(s.before) > 0 {
			call.Name += "_" + strconv.Itoa(i+1)
		}
		calls = append(calls, call)
	}
	for name, value := range s.secrets {
		if strings.Contains(logs.String(), value) {
			t.Errorf("the value of %s is in the log", name)
		}
	}
	return calls
}

// scriptedProvider is the provider: it notes what it is asked and gives the answers of the step.
type scriptedProvider struct {
	t       *testing.T
	answers []answer
	asked   []exchange
	seen    map[string]bool // values of the headers in goldenIgnore
}

func (p *scriptedProvider) run(h http.Handler, s scenario, st step) golden {
	p.t.Helper()
	p.answers, p.asked = st.answers, []exchange{}
	settings := maps.Clone(s.settings)
	for name, value := range s.secrets {
		settings[name] = value
	}
	raw, err := json.Marshal(with(st.body, "settings", settings))
	if err != nil {
		p.t.Fatal(err)
	}
	path := map[string]string{"check": "/v1/check", "invoice": "/v1/invoices", "status": "/v1/status", "webhook": "/v1/webhook", "refund": "/v1/refund"}[st.op]
	r := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(raw))
	r.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if len(p.answers) != 0 {
		p.t.Errorf("%s: the provider was not asked for %d of its answers", st.op, len(p.answers))
	}
	for name, value := range s.secrets {
		if strings.Contains(w.Body.String(), value) {
			p.t.Errorf("%s: the value of %s is in the answer to the panel", st.op, name)
		}
	}
	return golden{Name: s.name, Op: st.op, Settings: s.settings, Secrets: s.secrets, Body: st.body, Provider: p.asked,
		Ignore: goldenIgnore, V1: v1Answer{Status: w.Code, Body: w.Body.Bytes()}}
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
		value := r.Header.Get(name)
		if value == "" || p.seen[value] {
			p.t.Errorf("header %s has %q, want a new value", name, value)
		}
		p.seen[value] = true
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

// notification is the body of a webhook as the panel hands it over.
func notification(ip, body string, headers map[string][]string) map[string]any {
	return map[string]any{"remote_ip": ip, "headers": headers, "body": []byte(body)}
}
