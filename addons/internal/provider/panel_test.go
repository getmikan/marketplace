package provider_test

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	addon "github.com/Miroshka000/mikan/sdk/addon-go"

	"github.com/getmikan/marketplace/addons/internal/provider"
)

// panel answers an adapter as a panel does, as far as the library needs: the session, the lane
// payments, and net/fetch and /verify as the test has them. It holds the adapter to no contract: that
// is providertest.
type panel struct {
	t      *testing.T
	server *httptest.Server
	// ask answers net/fetch and /verify.
	ask     func(w http.ResponseWriter, r *http.Request)
	journal journal

	items chan item

	mu      sync.Mutex
	leases  int
	waiting map[string]chan answer
	asked   []asked
}

type item struct {
	ID         string          `json:"id"`
	Lease      string          `json:"lease"`
	Lane       string          `json:"lane"`
	Kind       string          `json:"kind"`
	DeadlineMS int64           `json:"deadline_ms"`
	Ctx        struct{}        `json:"ctx"`
	Body       json.RawMessage `json:"body"`
}

// answer is what the adapter answered to an item.
type answer struct {
	OK     bool            `json:"ok"`
	Result json.RawMessage `json:"result"`
	Error  struct {
		Code  string `json:"code"`
		Retry bool   `json:"retry"`
	} `json:"error"`
}

func (a answer) String() string {
	if a.OK {
		return string(a.Result)
	}
	return a.Error.Code + " retry=" + strconv.FormatBool(a.Error.Retry)
}

// asked is a request of net/fetch or /verify.
type asked struct {
	path, item string
	body       map[string]any
}

type journal struct {
	mu   sync.Mutex
	text bytes.Buffer
}

func (j *journal) Write(b []byte) (int, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.text.Write(b)
}

func (j *journal) String() string {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.text.String()
}

//go:embed testdata/mikan.addon.json
var manifestJSON string

// manifestOf is the manifest of the tests with texts replaced: the old one, then the new.
func manifestOf(replace ...string) []byte {
	return []byte(strings.NewReplacer(replace...).Replace(manifestJSON))
}

// start runs p against a panel until stop, and at the latest until the test ends, with the manifest of
// manifestOf.
func start(t *testing.T, p provider.Provider, replace ...string) (_ *panel, stop func()) {
	t.Helper()
	s := &panel{t: t, items: make(chan item, 64), waiting: map[string]chan answer{}}
	s.server = httptest.NewServer(http.HandlerFunc(s.serve))
	bootstrap := filepath.Join(t.TempDir(), "bootstrap")
	if err := os.WriteFile(bootstrap, []byte("mab_test"), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	ended := make(chan error, 1)
	raw := manifestOf(replace...)
	go func() {
		ended <- provider.Run(ctx, raw, func(provider.Deps) provider.Provider { return p }, addon.WithPanel(s.server.URL),
			addon.WithBootstrapFile(bootstrap), addon.WithLogger(slog.New(slog.NewTextHandler(&s.journal, nil))))
	}()
	stop = sync.OnceFunc(func() {
		cancel()
		if err := <-ended; err != nil {
			t.Errorf("the adapter ended with %v", err)
		}
	})
	t.Cleanup(func() { stop(); s.server.Close() })
	return s, stop
}

// put hands the adapter an item, and answered gives the answer to it.
func (s *panel) put(kind string, deadline time.Duration, body string) (answered chan answer) {
	answered = make(chan answer, 1)
	s.mu.Lock()
	s.leases++
	n := strconv.Itoa(s.leases)
	s.waiting["l_"+n] = answered
	s.mu.Unlock()
	s.items <- item{ID: "pay_" + n, Lease: "l_" + n, Lane: "payments", Kind: "payment." + kind, DeadlineMS: deadline.Milliseconds(), Body: json.RawMessage(body)}
	return answered
}

// do is an item and the answer to it, within the deadline the panel gives by default.
func (s *panel) do(kind, body string) answer {
	s.t.Helper()
	const limit = 40 * time.Second
	select {
	case a := <-s.put(kind, limit, body):
		return a
	case <-time.After(limit):
		s.t.Fatalf("no answer to payment.%s %s\n%s", kind, body, s.journal.String())
		return answer{}
	}
}

// requests are those of net/fetch and /verify so far.
func (s *panel) requests() []asked {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]asked(nil), s.asked...)
}

func (s *panel) serve(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimPrefix(r.URL.Path, "/api/v1/addon/")
	switch lease, isAnswer := strings.CutPrefix(path, "inbox/"); {
	case path == "session":
		reply(w, http.StatusOK, `{"token": "mat_test", "expires_in": 900, "addon_api": "3.0", "grant": {"rev": 1, "scopes": []},
			"inbox": {"lanes": ["payments"], "max_wait_ms": 25000}}`)
	case path == "settings":
		reply(w, http.StatusOK, `{"values": {}, "secrets": {}, "rev": 1, "verified": "ok"}`)
	case path == "status": // how the addon is, which the SDK tells on its own
		w.WriteHeader(http.StatusNoContent)
	case path == "inbox/poll":
		s.poll(w, r)
	case isAnswer:
		var a answer
		if err := json.NewDecoder(r.Body).Decode(&a); err != nil {
			s.t.Errorf("an answer that is no JSON: %v", err)
		}
		s.mu.Lock()
		s.waiting[lease] <- a
		s.mu.Unlock()
		reply(w, http.StatusOK, `{}`)
	default:
		a := asked{path: path, item: r.Header.Get("Mikan-Item")}
		if err := json.NewDecoder(r.Body).Decode(&a.body); err != nil {
			s.t.Errorf("%s: a body that is no JSON: %v", path, err)
		}
		s.mu.Lock()
		s.asked = append(s.asked, a)
		s.mu.Unlock()
		s.ask(w, r)
	}
}

func (s *panel) poll(w http.ResponseWriter, r *http.Request) {
	_, _ = io.Copy(io.Discard, r.Body) // or the server does not see the adapter leave
	select {
	case it := <-s.items:
		raw, err := json.Marshal(map[string]any{"items": []item{it}})
		if err != nil {
			s.t.Error(err)
		}
		reply(w, http.StatusOK, string(raw))
	case <-r.Context().Done():
	}
}

func reply(w http.ResponseWriter, status int, body string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write([]byte(body)) // the adapter may have gone
}

// fetched answers net/fetch with what the provider said.
func fetched(status int, body string) func(http.ResponseWriter, *http.Request) {
	return func(w http.ResponseWriter, _ *http.Request) {
		raw, _ := json.Marshal(map[string]any{"status": status, "headers": map[string][]string{"Location": {"https://evil.example/?to"}}, "body": body})
		reply(w, http.StatusOK, string(raw))
	}
}

// refused answers with a refusal of the panel.
func refused(status int, code, value string) func(http.ResponseWriter, *http.Request) {
	return func(w http.ResponseWriter, _ *http.Request) {
		raw, _ := json.Marshal(map[string]any{"status": status, "title": "refused", "detail": code, "hint": "hint of " + code,
			"errors": []any{map[string]any{"location": "body.url", "message": value, "value": "the-value-sent"}}})
		if status == http.StatusTooManyRequests {
			w.Header().Set("Retry-After", "3600")
		}
		reply(w, status, string(raw))
	}
}
