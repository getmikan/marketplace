package providertest

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	addon "github.com/Miroshka000/mikan/sdk/addon-go"
	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"
	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"

	"github.com/getmikan/marketplace/addons/internal/provider"
)

const (
	bootstrap = "mab_providertest"
	// tokenLife is the panel's: the SDK renews its token well before.
	tokenLife = 15 * time.Minute
	pollWait  = 25 * time.Second
	// startWithin is how long an adapter has to begin its first poll, stopWithin to end: the SDK gives
	// the handlers 8 seconds.
	startWithin = 10 * time.Second
	stopWithin  = 15 * time.Second
	// requestMax is more than the panel takes of any request.
	requestMax = 2 << 20
)

// Config is an installation of a payment adapter: its manifest and what the admin has entered.
type Config struct {
	Manifest []byte
	Settings map[string]any
	// Secrets are the values by the names of the manifest. One that is not here, or is "", is not set.
	Secrets map[string]string
	// Provider answers for the hosts of api_hosts; nil is a network with nobody on it. Handler makes
	// one of an http.Handler.
	Provider http.RoundTripper
}

// Run works as an adapter with the options given until ctx ends, as addon.App.Run does.
type Run func(ctx context.Context, opts ...addon.Option) error

// Panel is a panel with one installation. Its methods are safe for concurrent use.
type Panel struct {
	t         testing.TB
	contract  *contract
	manifest  *manifest.Manifest
	raw       []byte
	provider  http.RoundTripper
	server    *httptest.Server
	bootstrap string // the file
	journal   journal
	closed    chan struct{}
	quiet     bool          // the journal is not for the output of the test
	fetches   chan struct{} // the places of net/fetch
	kv        KV

	mu       sync.Mutex
	ahead    time.Duration
	saved    form
	rev      int64
	sessions int
	known    []string // every value a secret has had
	calls    []Call
	failures map[string][]time.Time // of /verify, by the secret
	queue    queue
}

// form is what the admin has entered, saved or about to be.
type form struct {
	settings map[string]any
	secrets  map[string]string
	// reenter are the secrets the panel cannot read any more.
	reenter map[string]bool
}

func (f form) clone() form {
	return form{maps.Clone(f.settings), maps.Clone(f.secrets), maps.Clone(f.reenter)}
}

// set are the names of the secrets with a value, in order.
func (f form) set() []string {
	names := []string{}
	for name, value := range f.secrets {
		if value != "" && !f.reenter[name] {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return names
}

// Call is a request of the adapter to the panel.
type Call struct {
	Method, Path string
	// Item is Mikan-Item: the item of the queue the request was made for.
	Item string
	// Status and Code are of the answer; Code is "" for one that is no refusal.
	Status int
	Code   string
}

// New is a panel that runs until the test ends.
func New(t testing.TB, c Config) *Panel {
	t.Helper()
	rules, err := readContract()
	if err != nil {
		t.Fatal("providertest: the contract: ", err)
	}
	raw := provider.Manifest(c.Manifest)
	m, err := manifest.Parse(raw)
	if err != nil {
		t.Fatal("providertest: the manifest: ", err)
	}
	if m.Contributes.Payment == nil {
		t.Fatal("providertest: the manifest is of no payment adapter: it has no contributes.payment")
	}
	p := &Panel{t: t, contract: rules, manifest: m, raw: raw, provider: c.Provider, closed: make(chan struct{}),
		fetches: make(chan struct{}, fetchesAtOnce), failures: map[string][]time.Time{}}
	p.kv.now = p.now
	p.queue.init(rules)
	p.keep(form{settings: c.Settings, secrets: c.Secrets})
	p.bootstrap = filepath.Join(t.TempDir(), "bootstrap")
	if err := os.WriteFile(p.bootstrap, []byte(bootstrap+"\n"), 0o600); err != nil {
		t.Fatal("providertest: ", err)
	}
	p.server = httptest.NewServer(http.HandlerFunc(p.serve))
	t.Cleanup(p.close)
	return p
}

func (p *Panel) close() {
	close(p.closed)
	p.server.Close()
	if where := p.leakIn([]byte(p.Journal())); where != "" {
		p.t.Errorf("providertest: the journal of the adapter has the value of a secret (%s)", where)
	} else if p.t.Failed() && !p.quiet {
		p.t.Logf("the journal of the adapter:\n%s", p.Journal())
	}
}

// Options are what an addon.App runs against this panel with.
func (p *Panel) Options() []addon.Option {
	return []addon.Option{addon.WithManifest(p.raw), addon.WithPanel(p.server.URL), addon.WithBootstrapFile(p.bootstrap),
		addon.WithLogger(slog.New(slog.NewTextHandler(&p.journal, nil)))}
}

// Start runs an adapter until stop is called or the test ends, and returns once it polls the lane.
// Another may be started after it, on the same store: that is a restart of its container.
func (p *Panel) Start(run Run) (stop func()) {
	p.t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	ended := make(chan error, 1)
	go func() { ended <- run(ctx, p.Options()...) }()
	stop = sync.OnceFunc(func() {
		cancel()
		select {
		case err := <-ended:
			if err != nil {
				p.t.Errorf("providertest: the adapter ended with an error: %v", err)
			}
			p.queue.hungUp()
		case <-time.After(stopWithin):
			p.t.Error("providertest: the adapter does not stop")
		}
	})
	select {
	case <-p.queue.polled():
	case err := <-ended:
		cancel()
		p.t.Fatalf("providertest: the adapter ended before its first poll: %v", err)
	case <-time.After(startWithin):
		cancel()
		p.t.Fatal("providertest: the adapter does not poll the lane payments")
	}
	p.t.Cleanup(stop)
	return stop
}

// Save is the admin who saves the form. The adapter hears of it by settings.changed.
func (p *Panel) Save(settings map[string]any, secrets map[string]string) {
	p.keep(form{settings: settings, secrets: secrets})
	p.mu.Lock()
	rev := p.rev
	p.mu.Unlock()
	p.queue.tell(kindSettingsChanged, map[string]any{"rev": rev})
}

// Reenter makes the saved value of a secret one the panel cannot read, until it is saved again.
func (p *Panel) Reenter(name string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.saved.reenter == nil {
		p.saved.reenter = map[string]bool{}
	}
	p.saved.reenter[name] = true
}

func (p *Panel) keep(f form) {
	f = f.clone()
	if f.settings == nil {
		f.settings = map[string]any{}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.saved = f
	p.rev++
	p.remember(f)
}

// remember has every answer from now on searched for the secrets of f. The caller holds mu.
func (p *Panel) remember(f form) {
	for _, value := range f.secrets {
		if !slices.Contains(p.known, value) {
			p.known = append(p.known, value)
		}
	}
}

// Advance moves the clock of the store and of the failed checks of signatures forward.
func (p *Panel) Advance(d time.Duration) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.ahead += d
}

func (p *Panel) now() time.Time {
	p.mu.Lock()
	defer p.mu.Unlock()
	return time.Now().Add(p.ahead)
}

// KV is the store of the installation.
func (p *Panel) KV() *KV { return &p.kv }

// Calls are the requests of the adapter answered so far, but for the handshakes and the queue.
func (p *Panel) Calls() []Call {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.calls)
}

// Journal is what the adapter has written into its journal.
func (p *Panel) Journal() string { return p.journal.String() }

// journal is a buffer the adapter writes into while the test reads.
type journal struct {
	mu   sync.Mutex
	text strings.Builder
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

// reply is an answer of the panel to the adapter.
type reply struct {
	status int
	header http.Header
	body   []byte
	code   string // of a refusal
}

// refusal is an answer of an operation that does not do what it was asked.
type refusal struct {
	status     int
	code       string
	location   string
	message    string
	value      any
	retryAfter int // seconds
}

func (r *refusal) Error() string { return r.code }

// statuses are of errors.yaml, for the refusals this panel has.
var statuses = map[addonauth.Code]int{
	addonauth.CodeBootstrapInvalid:   http.StatusUnauthorized,
	addonauth.CodeEgressDenied:       http.StatusForbidden,
	addonauth.CodeFetchFailed:        http.StatusBadGateway,
	addonauth.CodeFetchTimeout:       http.StatusGatewayTimeout,
	addonauth.CodeInjectInvalid:      http.StatusUnprocessableEntity,
	addonauth.CodeKVQuotaExceeded:    http.StatusInsufficientStorage,
	addonauth.CodeKVValueTooLarge:    http.StatusRequestEntityTooLarge,
	addonauth.CodeKVVersionMismatch:  http.StatusPreconditionFailed,
	addonauth.CodeLeaseNotExtendable: http.StatusConflict,
	addonauth.CodeLeaseUnknown:       http.StatusNotFound,
	addonauth.CodeProblemsInvalid:    http.StatusUnprocessableEntity,
	addonauth.CodeRateLimited:        http.StatusTooManyRequests,
	addonauth.CodeSecretHostDenied:   http.StatusForbidden,
	addonauth.CodeSecretRefOnly:      http.StatusForbidden,
	addonauth.CodeSecretUnknown:      http.StatusNotFound,
	addonauth.CodeSecretUnset:        http.StatusConflict,
	addonauth.CodeUnauthorized:       http.StatusUnauthorized,
}

// refuse is the refusal of errors.yaml by its code; value is errors[0].value there.
func refuse(code addonauth.Code, value string) *refusal {
	r := &refusal{status: statuses[code], code: string(code), message: string(code)}
	if value != "" {
		r.value = value
	}
	return r
}

// misformed is a request that is not of the form of its operation, whatever the installation.
func misformed(location, code string) *refusal {
	return &refusal{status: http.StatusUnprocessableEntity, code: "validation", location: location, message: code}
}

func (r *refusal) reply() reply {
	doc := map[string]any{"type": "about:blank", "title": http.StatusText(r.status), "status": r.status, "detail": r.code}
	if r.value != nil || r.location != "" {
		doc["errors"] = []any{map[string]any{"location": r.location, "message": r.message, "value": r.value}}
	}
	out := jsonReply(r.status, doc)
	out.header.Set("Content-Type", "application/problem+json")
	if r.retryAfter > 0 {
		out.header.Set("Retry-After", strconv.Itoa(r.retryAfter))
	}
	out.code = r.code
	return out
}

func jsonReply(status int, doc any) reply {
	raw, err := json.Marshal(doc)
	if err != nil {
		panic("providertest: " + err.Error()) // of values this package makes
	}
	return reply{status: status, header: http.Header{"Content-Type": {"application/json"}}, body: raw}
}

func (p *Panel) serve(w http.ResponseWriter, r *http.Request) {
	out := p.answer(r)
	if where := p.leakIn(out.wire()); where != "" {
		p.t.Errorf("providertest: the answer to %s %s has the value of a secret (%s)", r.Method, r.URL.Path, where)
	}
	maps.Copy(w.Header(), out.header)
	w.WriteHeader(out.status)
	_, _ = w.Write(out.body) // the adapter may have gone
}

// wire is all of the answer the adapter could read.
func (r reply) wire() []byte {
	var b strings.Builder
	for name, values := range r.header {
		b.WriteString(name + ": " + strings.Join(values, ", ") + "\n")
	}
	b.Write(r.body)
	return []byte(b.String())
}

func (p *Panel) answer(r *http.Request) reply {
	path := strings.TrimPrefix(r.URL.EscapedPath(), "/api/v1/addon/")
	if path == "session" {
		return p.handshake(r)
	}
	if !p.knows(r.Header.Get("Authorization")) {
		return refuse(addonauth.CodeUnauthorized, "").reply()
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, requestMax))
	if err != nil {
		return misformed("body", "unreadable").reply()
	}
	if of, ok := strings.CutPrefix(path, "inbox/"); ok {
		return p.inbox(r, of, body)
	}
	out := p.operation(r, path, body)
	p.mu.Lock()
	p.calls = append(p.calls, Call{Method: r.Method, Path: path, Item: r.Header.Get("Mikan-Item"), Status: out.status, Code: out.code})
	p.mu.Unlock()
	return out
}

func (p *Panel) operation(r *http.Request, path string, body []byte) reply {
	head, rest, _ := strings.Cut(path, "/")
	switch {
	case r.Method == http.MethodGet && path == "settings":
		return p.settings()
	case r.Method == http.MethodPost && path == "status":
		return reply{status: http.StatusNoContent}
	case r.Method == http.MethodPost && path == "net/fetch":
		return p.fetch(r, body)
	case head == "secrets":
		return p.secret(r, rest, body)
	case head == "kv":
		return p.kv.serve(r, rest, body)
	}
	p.t.Errorf("providertest: this panel does not have %s %s", r.Method, r.URL.Path)
	return reply{status: http.StatusNotFound}
}

func tokenOf(session int) string { return "mat_providertest_" + strconv.Itoa(session) }

// knows tells whether a request comes with the token of one of the last two sessions.
func (p *Panel) knows(authorization string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	for session := p.sessions; session > max(p.sessions-2, 0); session-- {
		if authorization == "Bearer "+tokenOf(session) {
			return true
		}
	}
	return false
}

func (p *Panel) handshake(r *http.Request) reply {
	if r.Method != http.MethodPost || r.Header.Get("Authorization") != "Bootstrap "+bootstrap {
		return refuse(addonauth.CodeBootstrapInvalid, "").reply()
	}
	p.mu.Lock()
	p.sessions++
	token := tokenOf(p.sessions)
	p.mu.Unlock()
	m := p.manifest
	_, iid, _ := strings.Cut(m.Ref, "/")
	return jsonReply(http.StatusOK, map[string]any{
		"token": token, "expires_in": int(tokenLife.Seconds()), "addon_api": "3.0",
		"addon":    map[string]any{"iid": iid, "ref": m.Ref, "version": m.Version, "epoch": 1},
		"features": []string{},
		"grant": map[string]any{"rev": 1, "state": "active", "scopes": []any{}, "contacts": map[string]any{"window_days": 0},
			"denied_optional": []any{}, "inactive": []any{}},
		// No rate: the SDK would pace a test by the panel's 20 requests a second.
		"limits": map[string]any{},
		"inbox":  map[string]any{"lanes": []string{laneControl, lanePayments}, "max_wait_ms": pollWait.Milliseconds()}, "deprecations": []any{},
	})
}

func (p *Panel) settings() reply {
	p.mu.Lock()
	defer p.mu.Unlock()
	secrets := map[string]any{}
	set := p.saved.set()
	for name := range p.manifest.Secrets {
		secrets[name] = map[string]any{"set": slices.Contains(set, name)}
	}
	return jsonReply(http.StatusOK, map[string]any{"values": p.saved.settings, "secrets": secrets, "rev": p.rev, "verified": "ok"})
}
