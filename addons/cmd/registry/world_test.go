package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/getmikan/marketplace/addons/internal/github"
	"github.com/getmikan/marketplace/addons/internal/registry"
	"github.com/getmikan/marketplace/addons/internal/trustdoc"
)

// testKey is a key of the tests alone: anybody can make it from its name.
func testKey(name string) ed25519.PrivateKey {
	seed := sha256.Sum256([]byte("marketplace test key: " + name))
	return ed25519.NewKeyFromSeed(seed[:])
}

func textOf(name string) string { return trustdoc.KeyText(trustdoc.PublicOf(testKey(name))) }

func pemOf(t *testing.T, name string) string {
	t.Helper()
	der, err := x509.MarshalPKCS8PrivateKey(testKey(name))
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))
}

// world is GitHub with the registry and its authors, and the commands over them.
type world struct {
	t       *testing.T
	root    string // the checkout of main
	prev    string // the last release
	dist    string // the next one
	summary string
	now     time.Time
	env     map[string]string
	api     string

	repos    map[int64]github.Repo
	releases map[string]map[string][]byte // by owner/name
	tree     map[string]any               // the last one posted
	main     string
	refuse   bool // main has moved
	pulls    []map[string]any
	bodies   []string
}

func newWorld(t *testing.T) *world {
	t.Helper()
	w := &world{t: t, root: t.TempDir(), prev: t.TempDir(), now: time.Date(2027, 3, 5, 12, 0, 0, 0, time.UTC),
		repos: map[int64]github.Repo{}, releases: map[string]map[string][]byte{}}
	w.summary = filepath.Join(t.TempDir(), "summary.md")
	w.env = map[string]string{keySecret: pemOf(t, "registry"), tokenSecret: "tok", summaryFile: w.summary}
	w.write("v3/revoked.json", `{"keys": [], "refs": [], "versions": [], "min_safe": {}}`)
	srv := httptest.NewServer(w)
	t.Cleanup(srv.Close)
	w.api = srv.URL
	return w
}

func (w *world) write(name, body string) {
	w.t.Helper()
	file := filepath.Join(w.root, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		w.t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(body), 0o644); err != nil {
		w.t.Fatal(err)
	}
}

// ServeHTTP is GitHub. A run asks it one thing after another.
func (w *world) ServeHTTP(rw http.ResponseWriter, r *http.Request) {
	reply := func(v any) { _ = json.NewEncoder(rw).Encode(v) }
	var in map[string]any
	_ = json.NewDecoder(r.Body).Decode(&in)
	var id int64
	switch path := r.URL.Path; {
	case path == "/search/repositories":
		items := []github.Repo{}
		for _, repo := range w.repos {
			items = append(items, repo)
		}
		reply(map[string]any{"items": items})
	case scan(path, "/repositories/%d", &id) && w.repos[id].ID != 0:
		reply(w.repos[id])
	case strings.HasSuffix(path, "/releases/latest"):
		w.latest(rw, strings.TrimSuffix(strings.TrimPrefix(path, "/repos/"), "/releases/latest"))
	case strings.Contains(path, "/releases/assets/"):
		w.asset(rw, path)
	case r.Method == http.MethodGet && strings.HasSuffix(path, "/pulls"):
		reply([]any{})
	case strings.HasPrefix(path, "/repos/getmikan/reg/git/commits/"):
		reply(map[string]any{"tree": map[string]any{"sha": "tree"}})
	case strings.HasSuffix(path, "/git/trees"):
		w.tree = in
		reply(map[string]any{"sha": "tree"})
	case strings.HasSuffix(path, "/git/commits"):
		reply(map[string]any{"sha": "commit-on-" + in["parents"].([]any)[0].(string)})
	case strings.HasSuffix(path, "/git/refs"):
	case strings.HasSuffix(path, "/git/refs/heads/main") && !w.refuse:
		w.main = in["sha"].(string)
		w.checkout()
	case r.Method == http.MethodPost && strings.HasSuffix(path, "/pulls"):
		w.pulls = append(w.pulls, in)
	default:
		http.Error(rw, "no", http.StatusNotFound)
	}
}

func scan(path, form string, id *int64) bool {
	n, err := fmt.Sscanf(path, form, id)
	return n == 1 && err == nil
}

var assetNames = []string{trustdoc.ManifestFile, trustdoc.ManifestFile + trustdoc.SigSuffix}

func (w *world) latest(rw http.ResponseWriter, repo string) {
	assets := []any{}
	for i, name := range assetNames {
		if w.releases[repo][name] != nil {
			assets = append(assets, map[string]any{"id": i, "name": name})
		}
	}
	_ = json.NewEncoder(rw).Encode(map[string]any{"published_at": "2027-03-05T09:30:00Z", "assets": assets})
}

func (w *world) asset(rw http.ResponseWriter, path string) {
	repo, id, _ := strings.Cut(strings.TrimPrefix(path, "/repos/"), "/releases/assets/")
	_, _ = rw.Write(w.releases[repo][assetNames[id[0]-'0']])
}

// checkout puts the tree a run made into the registry, as a pull after the run does.
func (w *world) checkout() {
	for _, item := range w.tree["tree"].([]any) {
		file := item.(map[string]any)
		if body, ok := file["content"].(string); ok {
			w.write(file["path"].(string), body)
		} else if err := os.Remove(filepath.Join(w.root, filepath.FromSlash(file["path"].(string)))); err != nil {
			w.t.Error(err)
		}
	}
}

// release makes a version of ref the latest release of its repository.
func (w *world) release(id int64, ref, version string, more string) {
	w.t.Helper()
	ns, _, _ := strings.Cut(ref, "/")
	w.repos[id] = github.Repo{ID: id, FullName: ref, Owner: github.Account{ID: 100 + id, Login: ns}}
	body := fmt.Appendf(nil, `{"manifest": 3, "ref": %q, "version": %q, "name": {"en": "A"}, "description": {"en": "B"}, %s
		"publisher": {"ns": %q, "key": %q}, "engines": {"addon-api": ">=3.0 <4"},
		"runtime": {"type": "container", "image": "ghcr.io/%s", "digest": "sha256:%s"}}`,
		ref, version, more, ns, textOf(ns), ref, trustdoc.SHA256([]byte(version)))
	signed, err := trustdoc.SignManifest(body, testKey(ns))
	if err != nil {
		w.t.Fatal(err)
	}
	w.releases[ref] = map[string][]byte{assetNames[0]: signed.Body, assetNames[1]: signed.Sig}
}

// run runs a command and gives what it printed.
func (w *world) run(args ...string) (string, error) {
	var out bytes.Buffer
	c := command{now: func() time.Time { return w.now }, env: func(name string) string { return w.env[name] }, out: &out,
		github: func(token, registry string) *github.Client {
			gh := github.New(token, registry)
			gh.API, gh.Waits = w.api, nil
			return gh
		}}
	err := c.run(w.t.Context(), args)
	return out.String(), err
}

func (w *world) sync(more ...string) (string, error) {
	return w.run(append([]string{"sync", "-root", w.root, "-registry", "getmikan/reg", "-base", "base"}, more...)...)
}

func (w *world) build(more ...string) error {
	w.dist = w.t.TempDir()
	_, err := w.run(append([]string{"build", "-root", w.root, "-key", textOf("registry"), "-previous", w.prev, "-out", w.dist}, more...)...)
	return err
}

// publish makes the next release and checks it as a server does.
func (w *world) publish(more ...string) {
	w.t.Helper()
	if err := w.build(more...); err != nil {
		w.t.Fatal(err)
	}
	if _, err := w.run("verify", "-key", textOf("registry"), w.dist); err != nil {
		w.t.Fatal(err)
	}
	w.prev = w.dist
}

func (w *world) same(next, last string) string {
	w.t.Helper()
	out, err := w.run("same", "-key", textOf("registry"), filepath.Join(next, trustdoc.RootFile), filepath.Join(last, trustdoc.RootFile))
	if err != nil {
		w.t.Fatal(err)
	}
	return strings.TrimSpace(out)
}

// put lets the last pull request in.
func (w *world) put() {
	w.checkout()
	w.pulls = nil
}

func refused(t *testing.T, name string, err error, want string) {
	t.Helper()
	if err == nil {
		t.Errorf("%s: taken", name)
	} else if !strings.Contains(err.Error(), want) {
		t.Errorf("%s: %q does not say %q", name, err, want)
	}
}

// v2Key is the key of the registry as the packages of protocol v2 have it.
const v2Key = "BKCw8Uf/qo3xSrYL+jwWyEThn/PXxHh0FiJvLDowmdc="

func TestPublicKey(t *testing.T) {
	key, err := parseKey(registry.PublicKey)
	if err != nil || base64.StdEncoding.EncodeToString(key) != v2Key {
		t.Errorf("%x, %v", key, err)
	}
}
