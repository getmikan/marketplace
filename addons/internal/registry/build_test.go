package registry

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addontrust"

	"github.com/getmikan/marketplace/addons/internal/github"
	"github.com/getmikan/marketplace/addons/internal/trustdoc"
)

func (w *world) publish(seq int64) (trustdoc.Files, trustdoc.Root) {
	w.t.Helper()
	files, err := w.tree().Publish(seq, testKey("registry"), w.now)
	if err != nil {
		w.t.Fatal(err)
	}
	set, err := trustdoc.Registry.OpenSet(files, trustdoc.PublicOf(testKey("registry")), w.now)
	if err != nil {
		w.t.Fatal(err)
	}
	return files, set.Root
}

func TestPublish(t *testing.T) {
	empty := newWorld(t)
	if files, root := empty.publish(1); len(files) != 2 || len(root.Addons) != 0 {
		t.Errorf("an empty registry: %v", paths(files))
	}

	w, a := listed(t, nil)
	w.merge(a.release(t, "acme/shop", "1.1.0", "acme", nil))
	files, root := w.publish(8)
	if root.Seq != 8 || root.Expires != trustdoc.Time(testNow.Add(7*24*time.Hour)) || len(root.Addons) != 1 || root.Addons[0].Tier != "community" {
		t.Errorf("root %+v", root)
	}
	doc := string(files["addon.acme.shop.json"])
	for _, want := range []string{`"repo": "github.com/acme/shop"`, `"repo_id": 1`, `"owner_id": 100`, `"doc": "publisher.acme.json"`} {
		if !strings.Contains(doc, want) {
			t.Errorf("the doc has no %s:\n%s", want, doc)
		}
	}

	w.now = w.now.Add(8 * time.Hour)
	_, later := w.publish(9)
	if !SameContent(root, later) || root.Expires == later.Expires {
		t.Error("the next run lists something else")
	}
	w.revoke(`{"keys": [], "refs": [], "min_safe": {"acme/shop": "1.1.0"}, "versions": [
		{"ref": "acme/shop", "version": "1.0.0", "reason": "a leak", "at": "2027-03-04T00:00:00Z"},
		{"ref": "acme/shop", "version": "1.0.9", "reason": "a leak", "at": "2027-03-04T00:00:00Z"}]}`)
	files, revoked := w.publish(10)
	if SameContent(root, revoked) || !strings.Contains(string(files["addon.acme.shop.json"]), `"min_safe_version": "1.1.0"`) {
		t.Error("a revocation lists the same")
	}
	if got := w.tree().Unlisted(); len(got) != 1 || got[0] != "acme/shop 1.0.9" {
		t.Errorf("Unlisted: %v", got)
	}
	w.revoke(`{"keys": [], "refs": [{"ref": "acme/shop", "reason": "malware", "at": "2027-03-04T00:00:00Z"}], "min_safe": {}, "versions": []}`)
	if _, gone := w.publish(11); len(gone.Addons) != 0 || len(gone.RevokedRefs) != 1 {
		t.Errorf("a revoked addon: %+v", gone)
	}
}

// TestByHand: a file put into Git past the indexer does not get into the root.
func TestByHand(t *testing.T) {
	const listing, publisher = addonsDir + "acme/shop.json", publishersDir + "acme.json"
	replace := func(name, old, new string) func(*testing.T, *world) {
		return func(t *testing.T, w *world) {
			body := strings.Replace(string(w.files[name]), old, new, 1)
			if body == string(w.files[name]) {
				t.Fatalf("%s has no %s", name, old)
			}
			w.files[name] = []byte(body)
		}
	}
	// put lists a manifest the indexer has never seen.
	put := func(key string, sign string, more fields) func(*testing.T, *world) {
		return func(t *testing.T, w *world) {
			s := signIn(t, addontrust.ContextManifest, sign, manifestOf(t, "acme/shop", "1.0.0", key, more))
			sha, l := trustdoc.SHA256(s.Body), w.tree().listings["acme/shop"]
			old := manifestPath(l.Versions[0].ManifestSHA256)
			delete(w.files, old)
			delete(w.files, old+trustdoc.SigSuffix)
			w.files[manifestPath(sha)], w.files[manifestPath(sha)+trustdoc.SigSuffix] = s.Body, s.Sig
			l.Versions[0].ManifestSHA256, l.Versions[0].ManifestSig = sha, strings.TrimSpace(string(s.Sig))
			w.files[listing] = []byte(jsonOf(t, l))
		}
	}
	for name, c := range map[string]struct {
		change func(*testing.T, *world)
		want   string
	}{
		"a manifest nobody signed":     {put("acme", "mallory", nil), "signature"},
		"a manifest of another key":    {put("mallory", "mallory", nil), "is no key of acme"},
		"a scope of never":             {put("acme", "acme", fields{"permissions": []any{fields{"scope": "users.link:read", "why": fields{"en": "x"}}}}), "users.link:read"},
		"another key of the publisher": {replace(publisher, textOf("acme"), textOf("mallory")), "is no key of acme"},
		"another owner":                {replace(publisher, `"owner_id": 100`, `"owner_id": 200`), "its owner is 100"},
		"no publisher":                 {func(t *testing.T, w *world) { delete(w.files, publisher) }, "there is no v3/publishers/acme.json"},
		"another place":                {func(t *testing.T, w *world) { w.files[addonsDir+"acme/other.json"] = w.files[listing] }, "it belongs at"},
		"a manifest of nobody": {func(t *testing.T, w *world) {
			w.files[manifestPath(trustdoc.SHA256([]byte("{}")))] = []byte("{}")
		}, "no addon has it"},
		"other bytes of a manifest": {func(t *testing.T, w *world) {
			w.files[manifestPath(w.tree().listings["acme/shop"].Versions[0].ManifestSHA256)] = []byte("{}")
		}, "sha256"},
		"no signature": {func(t *testing.T, w *world) {
			delete(w.files, manifestPath(w.tree().listings["acme/shop"].Versions[0].ManifestSHA256)+trustdoc.SigSuffix)
		}, "is missing"},
		"no versions":    {replace(listing, `"versions": [`, `"versions": [], "x": [`), "unknown field"},
		"a strange file": {func(t *testing.T, w *world) { w.files["v3/run.sh"] = []byte("x") }, "no such file belongs"},
		"no revocations": {func(t *testing.T, w *world) { delete(w.files, revokedPath) }, "nothing would stay revoked"},
		"a revocation of what": {func(t *testing.T, w *world) {
			w.revoke(`{"keys": [], "refs": [], "versions": [], "min_safe": {"acme/shpo": "1.0.0"}}`)
		}, "has no acme/shpo"},
	} {
		w, _ := listed(t, nil)
		c.change(t, w)
		tree, err := parse(w.files)
		if err == nil {
			err = tree.Check(w.now)
		}
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %q", name, err, c.want)
		}
	}
}

// TestCheckGone: an addon servers have goes away by a word of the maintainer alone.
func TestCheckGone(t *testing.T) {
	w, _ := listed(t, nil)
	_, root := w.publish(1)
	sha := w.tree().listings["acme/shop"].Versions[0].ManifestSHA256
	w.apply(github.Change{addonsDir + "acme/shop.json": nil, manifestPath(sha): nil, manifestPath(sha) + trustdoc.SigSuffix: nil})
	if err := w.tree().Check(w.now); err != nil {
		t.Fatal(err)
	}
	if err := w.tree().CheckGone(root); err == nil || !strings.Contains(err.Error(), "acme/shop is published") {
		t.Errorf("gone without a word: %v", err)
	}
	w.revoke(`{"keys": [], "refs": [{"ref": "acme/shop", "reason": "malware", "at": "2027-03-04T00:00:00Z"}], "min_safe": {}, "versions": []}`)
	if err := w.tree().CheckGone(root); err != nil {
		t.Errorf("revoked: %v", err)
	}
}

// TestTooManyFiles: a release GitHub would cut is refused, and a run lets nothing in that makes one.
func TestTooManyFiles(t *testing.T) {
	w := newWorld(t)
	add := func(i int) *author {
		ref := fmt.Sprintf("acme/a%d", i)
		return newAuthor(ref, int64(i), 100).release(t, ref, "1.0.0", "acme", nil)
	}
	// Three files of each addon, one of the publisher and two of the root.
	most := (trustdoc.MaxFiles - 3) / 3
	for i := 1; i <= most; i++ {
		src, err := ReadSource(add(i).repo, add(i).rel)
		if err != nil {
			t.Fatal(err)
		}
		next, err := w.tree().judge(src, w.now)
		if err != nil {
			t.Fatal(err)
		}
		w.apply(next.files)
	}
	if err := w.tree().Check(w.now); err != nil {
		t.Fatalf("%d addons: %v", most, err)
	}
	if p := w.run(add(most + 1)); len(p.Reviews) != 0 || !strings.Contains(p.text(), "over 900") {
		t.Errorf("one more: %s", p.text())
	}
}

func TestLoad(t *testing.T) {
	w, _ := listed(t, nil)
	dir := t.TempDir()
	if _, err := Load(dir); err == nil {
		t.Error("a checkout without v3/ is a registry")
	}
	w.files[publishersDir+keepFile] = nil
	for name, body := range w.files {
		file := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, body, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	tree, err := Load(dir)
	if err != nil || tree.Check(testNow) != nil || !sameFiles(tree.files, w.files) {
		t.Errorf("%v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "v3", "revoked.json"), make([]byte, fileMax+1), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(dir); err == nil || !strings.Contains(err.Error(), "over") {
		t.Errorf("a file over the limit: %v", err)
	}
}
