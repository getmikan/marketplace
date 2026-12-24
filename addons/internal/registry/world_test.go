package registry

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"maps"
	"strings"
	"testing"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addontrust"

	"github.com/getmikan/marketplace/addons/internal/github"
	"github.com/getmikan/marketplace/addons/internal/trustdoc"
)

var testNow = time.Date(2027, 3, 5, 12, 0, 0, 0, time.UTC)

// testKey is a key of the tests alone: anybody can make it from its name.
func testKey(name string) ed25519.PrivateKey {
	seed := sha256.Sum256([]byte("marketplace test key: " + name))
	return ed25519.NewKeyFromSeed(seed[:])
}

func textOf(name string) string { return trustdoc.KeyText(trustdoc.PublicOf(testKey(name))) }

func fpOf(name string) string { return addontrust.Fingerprint(trustdoc.PublicOf(testKey(name))) }

type fields map[string]any

// signIn signs body in a context, as a .sig file has it.
func signIn(t *testing.T, ctx addontrust.Context, key string, body []byte) trustdoc.Signed {
	t.Helper()
	sig, err := addontrust.Sign(ctx, testKey(key), body)
	if err != nil {
		t.Fatal(err)
	}
	return trustdoc.Signed{Body: body, Sig: []byte(base64.StdEncoding.EncodeToString(sig) + "\n")}
}

// manifestOf is the manifest of a version of ref that names the key, with more fields.
func manifestOf(t *testing.T, ref, version, key string, more fields) []byte {
	t.Helper()
	ns := trustdoc.Namespace(ref)
	doc := fields{
		"manifest": 3, "ref": ref, "version": version, "name": fields{"en": "Addon"}, "description": fields{"en": "For the tests"},
		"source":    fields{"repo": "github.com/" + ref, "commit": trustdoc.SHA256([]byte(version))[:40]},
		"publisher": fields{"ns": ns, "key": textOf(key)}, "engines": fields{"addon-api": ">=3.0 <4"},
		"runtime": fields{"type": "container", "image": "ghcr.io/" + ref, "digest": "sha256:" + trustdoc.SHA256([]byte(ref+version))},
	}
	maps.Copy(doc, more)
	body, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	return body
}

// rotationOf is the rotation of ns from a key to the next one.
func rotationOf(t *testing.T, ns, from, to string, seq int64) trustdoc.Signed {
	t.Helper()
	body, err := json.Marshal(trustdoc.RotateDoc{Format: 3, NS: ns, OldFP: fpOf(from), NewKey: textOf(to), Seq: seq, At: trustdoc.Time(testNow)})
	if err != nil {
		t.Fatal(err)
	}
	return signIn(t, addontrust.ContextPublisherRotate, from, body)
}

// author is a repository of an author with its latest release.
type author struct {
	repo github.Repo
	rel  *github.Release
}

// newAuthor is the repository of ref, its id and its owner's, without a release.
func newAuthor(ref string, repoID, ownerID int64) *author {
	owner := trustdoc.Namespace(ref)
	return &author{repo: github.Repo{ID: repoID, FullName: ref, Owner: github.Account{ID: ownerID, Login: owner}, Topics: []string{Topic}}}
}

// release makes a signed manifest the latest release, with the rotations given.
func (a *author) release(t *testing.T, ref, version, key string, more fields, rotations ...trustdoc.Signed) *author {
	t.Helper()
	m := signIn(t, addontrust.ContextManifest, key, manifestOf(t, ref, version, key, more))
	files := map[string][]byte{trustdoc.ManifestFile: m.Body, trustdoc.ManifestFile + trustdoc.SigSuffix: m.Sig}
	for _, r := range rotations {
		files[trustdoc.RotateFile], files[trustdoc.RotateFile+trustdoc.SigSuffix] = r.Body, r.Sig
	}
	a.rel = &github.Release{PublishedAt: testNow, Files: files}
	return a
}

func (a *author) read() Read {
	repo := a.repo
	if a.rel == nil {
		return Read{Repo: &repo, Err: github.ErrNoRelease}
	}
	src, err := ReadSource(repo, a.rel)
	return Read{Repo: &repo, Source: src, Err: err}
}

// world is the registry between two runs.
type world struct {
	t     *testing.T
	files map[string][]byte
	prs   github.PullRequests
	now   time.Time
}

const noRevocations = `{"keys": [], "refs": [], "versions": [], "min_safe": {}}`

func newWorld(t *testing.T) *world {
	return &world{t: t, now: testNow, files: map[string][]byte{revokedPath: []byte(noRevocations)},
		prs: github.PullRequests{Open: map[string]int{}, Rejected: map[string]int{}}}
}

func (w *world) tree() *Tree {
	w.t.Helper()
	tree, err := parse(w.files)
	if err != nil {
		w.t.Fatal(err)
	}
	return tree
}

// run makes a plan over the authors; the registry stays as it is.
func (w *world) run(authors ...*author) Plan {
	w.t.Helper()
	tree := w.tree()
	known, found := map[int64]Read{}, map[int64]Read{}
	for _, a := range authors {
		if _, ok := tree.Repos()[a.repo.ID]; ok {
			known[a.repo.ID] = a.read()
		} else {
			found[a.repo.ID] = a.read()
		}
	}
	return MakePlan(State{Tree: tree, PRs: w.prs}, known, found, w.now)
}

func (w *world) apply(change github.Change) {
	for path, body := range change {
		if body == nil {
			delete(w.files, path)
		} else {
			w.files[path] = body
		}
	}
}

// merge runs over the authors and lets in what the run commits and asks to look at.
func (w *world) merge(authors ...*author) Plan {
	w.t.Helper()
	p := w.run(authors...)
	w.apply(p.Commit)
	for _, r := range p.Reviews {
		w.apply(r.Files)
	}
	if err := w.tree().Check(w.now); err != nil {
		w.t.Fatal(err)
	}
	return p
}

func (w *world) revoke(text string) { w.files[revokedPath] = []byte(text) }

// listed is a world with acme/shop 1.0.0, signed by the key acme.
func listed(t *testing.T, more fields) (*world, *author) {
	t.Helper()
	w := newWorld(t)
	a := newAuthor("acme/shop", 1, 100).release(t, "acme/shop", "1.0.0", "acme", more)
	if p := w.merge(a); len(p.Reviews) != 1 || len(p.Commit) != 0 {
		t.Fatalf("a new addon: %+v", p)
	}
	return w, a
}

// text is everything a plan says.
func (p Plan) text() string {
	var b strings.Builder
	for _, o := range p.Outcomes {
		fmt.Fprintln(&b, o.Repo, o.Text)
	}
	return b.String()
}

func jsonOf(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func sameFiles(a, b map[string][]byte) bool { return maps.EqualFunc(a, b, bytes.Equal) }
