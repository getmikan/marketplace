package registry

import (
	"strings"
	"testing"

	"github.com/Miroshka000/mikan/sdk/addon-go/addontrust"

	"github.com/getmikan/marketplace/addons/internal/github"
	"github.com/getmikan/marketplace/addons/internal/trustdoc"
)

// TestReadSource: what an author uploads is taken only when he signed these very bytes.
func TestReadSource(t *testing.T) {
	body := manifestOf(t, "acme/shop", "1.0.0", "acme", nil)
	good := signIn(t, addontrust.ContextManifest, "acme", body)
	release := func(body, sig []byte) *github.Release {
		files := map[string][]byte{trustdoc.ManifestFile: body}
		if sig != nil {
			files[trustdoc.ManifestFile+trustdoc.SigSuffix] = sig
		}
		return &github.Release{PublishedAt: testNow, Files: files}
	}
	for name, c := range map[string]struct {
		rel  *github.Release
		want string
	}{
		"nothing of v3":       {&github.Release{PublishedAt: testNow, Files: map[string][]byte{}}, "no mikan.addon.json"},
		"no signature":        {release(body, nil), "not signed"},
		"another context":     {release(body, signIn(t, addontrust.ContextPublisherRotate, "acme", body).Sig), "signature"},
		"another key":         {release(body, signIn(t, addontrust.ContextManifest, "mallory", body).Sig), "signature"},
		"other bytes":         {release(append([]byte(" "), body...), good.Sig), "signature"},
		"a key twice":         {release([]byte(strings.Replace(string(body), `"manifest":3`, `"manifest":3,"manifest":3`, 1)), good.Sig), "repeated"},
		"no time of release":  {&github.Release{Files: release(body, good.Sig).Files}, "when it came out"},
		"a rotation unsigned": {&github.Release{PublishedAt: testNow, Files: map[string][]byte{trustdoc.ManifestFile: body, trustdoc.ManifestFile + trustdoc.SigSuffix: good.Sig, trustdoc.RotateFile: []byte("{}")}}, "not signed"},
	} {
		if _, err := ReadSource(github.Repo{}, c.rel); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %q", name, err, c.want)
		}
	}
	src, err := ReadSource(github.Repo{}, release(body, good.Sig))
	if err != nil || src.Key != textOf("acme") || string(src.Signed.Body) != string(body) {
		t.Fatalf("a good one: %+v, %v", src, err)
	}
}

// TestRefused: what neither goes to main nor asks for a look.
func TestRefused(t *testing.T) {
	image := func(name string) fields {
		return fields{"runtime": fields{"type": "container", "image": name, "digest": "sha256:" + trustdoc.SHA256([]byte(name))}}
	}
	hosts := make([]any, egressMax+1)
	for i := range hosts {
		hosts[i] = fields{"host": string(rune('a'+i)) + ".acme.dev"}
	}
	for name, c := range map[string]struct {
		take func(t *testing.T, w *world) *author
		want string
	}{
		"the ns of somebody else": {func(t *testing.T, w *world) *author {
			return newAuthor("mallory/shop", 2, 200).release(t, "other/shop", "1.0.0", "mallory", nil)
		}, "is not the owner of the repository"},
		"a reserved ns": {func(t *testing.T, w *world) *author {
			return newAuthor("getmikan/shop", 2, 200).release(t, "getmikan/shop", "1.0.0", "mallory", nil)
		}, "is reserved"},
		"a name of GitHub taken again": {func(t *testing.T, w *world) *author {
			return newAuthor("acme/shop", 2, 200).release(t, "acme/shop", "1.1.0", "acme", nil)
		}, "belongs to another account"},
		"a new addon under a name taken again": {func(t *testing.T, w *world) *author {
			return newAuthor("acme/other", 2, 200).release(t, "acme/other", "1.0.0", "mallory", nil)
		}, "belongs to another account"},
		"a payment provider": {func(t *testing.T, w *world) *author {
			return newAuthor("acme/pay", 2, 100).release(t, "acme/pay", "1.0.0", "acme", fields{
				"contributes": fields{"payment": fields{"currencies": []any{"RUB"}, "api_hosts": []any{"api.acme.dev"}, "checkout_hosts": []any{"pay.acme.dev"}}}})
		}, "not for the tier community"},
		"a scope of never": {func(t *testing.T, w *world) *author {
			return newAuthor("acme/shop", 1, 100).release(t, "acme/shop", "1.1.0", "acme", fields{
				"permissions": []any{fields{"scope": "users.link:read", "why": fields{"en": "To read links"}}}})
		}, "users.link:read"},
		"an image on this server": {func(t *testing.T, w *world) *author {
			return newAuthor("acme/shop", 1, 100).release(t, "acme/shop", "1.1.0", "acme", image("localhost:5000/shop"))
		}, "not on a public registry"},
		"an image in a LAN": {func(t *testing.T, w *world) *author {
			return newAuthor("acme/shop", 1, 100).release(t, "acme/shop", "1.1.0", "acme", image("10.0.0.5:5000/shop"))
		}, "not on a public registry"},
		"an image on a bare name": {func(t *testing.T, w *world) *author {
			return newAuthor("acme/shop", 1, 100).release(t, "acme/shop", "1.1.0", "acme", image("registry:5000/shop"))
		}, "not on a public registry"},
		"too many hosts": {func(t *testing.T, w *world) *author {
			return newAuthor("acme/shop", 1, 100).release(t, "acme/shop", "1.1.0", "acme", fields{"egress": hosts})
		}, "at most 16 hosts"},
		"a mask": {func(t *testing.T, w *world) *author {
			return newAuthor("acme/shop", 1, 100).release(t, "acme/shop", "1.1.0", "acme", fields{"egress": []any{fields{"host": "*.acme.dev"}}})
		}, "a mask"},
		"texts that fill the index": {func(t *testing.T, w *world) *author {
			long := strings.Repeat("<", 2000)
			return newAuthor("acme/shop", 1, 100).release(t, "acme/shop", "1.1.0", "acme", fields{"description": fields{"en": long, "ru": long}})
		}, "/description: the name and the description take"},
		"an older version": {func(t *testing.T, w *world) *author {
			return newAuthor("acme/shop", 1, 100).release(t, "acme/shop", "0.9.0", "acme", nil)
		}, "not newer than 1.0.0"},
		"a version of another build": {func(t *testing.T, w *world) *author {
			return newAuthor("acme/shop", 1, 100).release(t, "acme/shop", "1.0.0+2", "acme", nil)
		}, "not newer than 1.0.0"},
		"other bytes of a version": {func(t *testing.T, w *world) *author {
			return newAuthor("acme/shop", 1, 100).release(t, "acme/shop", "1.0.0", "acme", fields{"description": fields{"en": "Changed"}})
		}, "other bytes"},
		"a revoked version": {func(t *testing.T, w *world) *author {
			w.revoke(`{"keys": [], "refs": [], "min_safe": {}, "versions": [{"ref": "acme/shop", "version": "1.1.0", "reason": "malware", "at": "2027-03-04T00:00:00Z"}]}`)
			return newAuthor("acme/shop", 1, 100).release(t, "acme/shop", "1.1.0", "acme", nil)
		}, "version 1.1.0 is revoked"},
		"a version below min_safe": {func(t *testing.T, w *world) *author {
			w.revoke(`{"keys": [], "refs": [], "min_safe": {"acme/shop": "1.2.0"}, "versions": []}`)
			return newAuthor("acme/shop", 1, 100).release(t, "acme/shop", "1.1.0", "acme", nil)
		}, "below 1.2.0"},
		"a revoked addon": {func(t *testing.T, w *world) *author {
			w.revoke(`{"keys": [], "refs": [{"ref": "acme/shop", "reason": "malware", "at": "2027-03-04T00:00:00Z"}], "min_safe": {}, "versions": []}`)
			return newAuthor("acme/shop", 1, 100).release(t, "acme/shop", "1.1.0", "acme", nil)
		}, "acme/shop is revoked"},
		"a revoked key": {func(t *testing.T, w *world) *author {
			w.revoke(`{"keys": [{"fp": "` + fpOf("acme") + `", "reason": "a leak", "at": "2027-03-04T00:00:00Z"}], "refs": [], "min_safe": {}, "versions": []}`)
			return newAuthor("acme/shop", 1, 100).release(t, "acme/shop", "1.1.0", "acme", nil)
		}, "a revoked key"},
		"the same version from another repository": {func(t *testing.T, w *world) *author {
			return newAuthor("acme/copy", 2, 100).release(t, "acme/shop", "1.0.0", "acme", nil)
		}, "is listed from github.com/acme/shop"},
		"another key while it has another addon": {func(t *testing.T, w *world) *author {
			w.merge(newAuthor("acme/other", 3, 100).release(t, "acme/other", "1.0.0", "acme", nil))
			return newAuthor("acme/shop", 1, 100).release(t, "acme/shop", "1.1.0", "acme2", nil)
		}, "acme/other"},
	} {
		t.Run(name, func(t *testing.T) {
			w, _ := listed(t, nil)
			p := w.run(c.take(t, w))
			if len(p.Commit) != 0 || len(p.Reviews) != 0 || len(p.Outcomes) != 1 || !p.Outcomes[0].Skip || !strings.Contains(p.text(), c.want) {
				t.Errorf("%d files, %d reviews, %q; want %q", len(p.Commit), len(p.Reviews), p.text(), c.want)
			}
		})
	}
}

// manyPorts are more new ways out than a pull request lists.
func manyPorts() []any {
	hosts := make([]any, egressMax)
	for i := range hosts {
		hosts[i] = fields{"host": string(rune('a'+i)) + ".acme.dev", "ports": []any{443, 8443, 9443, 10443}}
	}
	return hosts
}

// TestLooked: what waits for a person, and why.
func TestLooked(t *testing.T) {
	for name, c := range map[string]struct {
		take func(t *testing.T) *author
		want []string
	}{
		"a new addon of a known author": {func(t *testing.T) *author {
			return newAuthor("acme/other", 2, 100).release(t, "acme/other", "1.0.0", "acme", nil)
		}, []string{"new to the registry"}},
		"a new author": {func(t *testing.T) *author {
			return newAuthor("Other/tool", 2, 200).release(t, "other/tool", "1.0.0", "other", nil)
		}, []string{"new to the registry", "the publisher other", fpOf("other")}},
		"the holder of the bot": {func(t *testing.T) *author {
			return newAuthor("acme/shop", 1, 100).release(t, "acme/shop", "1.1.0", "acme", fields{"permissions": []any{fields{"scope": "bot:holder", "why": fields{"en": "It is a bot"}}}})
		}, []string{"scope bot:holder"}},
		"a new host": {func(t *testing.T) *author {
			return newAuthor("acme/shop", 1, 100).release(t, "acme/shop", "1.1.0", "acme", fields{"egress": []any{fields{"host": "api.acme.dev"}}})
		}, []string{"egress to api.acme.dev:443"}},
		"another key": {func(t *testing.T) *author {
			return newAuthor("acme/shop", 1, 100).release(t, "acme/shop", "1.1.0", "acme2", nil)
		}, []string{fpOf("acme"), fpOf("acme2"), "without a rotation"}},
		"another key among a hundred ports": {func(t *testing.T) *author {
			return newAuthor("acme/shop", 1, 100).release(t, "acme/shop", "1.1.0", "acme2", fields{"egress": manyPorts()})
		}, []string{"the key of acme is now " + fpOf("acme2") + ", it was " + fpOf("acme"), "without a rotation"}},
		"a rotation another key signed": {func(t *testing.T) *author {
			forged := signIn(t, addontrust.ContextPublisherRotate, "acme2", rotationOf(t, "acme", "acme", "acme2", 1).Body)
			return newAuthor("acme/shop", 1, 100).release(t, "acme/shop", "1.1.0", "acme2", nil, forged)
		}, []string{"does not lead"}},
		"a rotation of another ns": {func(t *testing.T) *author {
			return newAuthor("acme/shop", 1, 100).release(t, "acme/shop", "1.1.0", "acme2", nil, rotationOf(t, "other", "acme", "acme2", 1))
		}, []string{"does not lead"}},
		"a rotation to a third key": {func(t *testing.T) *author {
			return newAuthor("acme/shop", 1, 100).release(t, "acme/shop", "1.1.0", "acme2", nil, rotationOf(t, "acme", "acme", "acme3", 1))
		}, []string{"does not lead"}},
		"a repository renamed": {func(t *testing.T) *author {
			a := newAuthor("acme/shop", 1, 100).release(t, "acme/shop", "1.0.0", "acme", nil)
			a.repo.FullName = "acme/store"
			return a
		}, []string{"github.com/acme/store", "github.com/acme/shop"}},
		"an account renamed": {func(t *testing.T) *author {
			a := newAuthor("acme/shop", 1, 100).release(t, "acme/shop", "1.1.0", "acme", nil)
			a.repo.FullName, a.repo.Owner.Login = "acme-inc/shop", "acme-inc"
			return a
		}, []string{"github.com/acme-inc/shop"}},
		"another repository": {func(t *testing.T) *author {
			return newAuthor("acme/again", 2, 100).release(t, "acme/shop", "1.1.0", "acme", nil)
		}, []string{"another repository, github.com/acme/again with id 2"}},
		"built from the code of others": {func(t *testing.T) *author {
			return newAuthor("acme/shop", 1, 100).release(t, "acme/shop", "1.1.0", "acme", fields{"source": fields{"repo": "github.com/other/shop", "commit": trustdoc.ZeroCommit}})
		}, []string{"github.com/other/shop"}},
	} {
		t.Run(name, func(t *testing.T) {
			w, _ := listed(t, nil)
			before := w.files
			p := w.run(c.take(t))
			if len(p.Commit) != 0 || len(p.Reviews) != 1 {
				t.Fatalf("%d files, %d reviews: %s", len(p.Commit), len(p.Reviews), p.text())
			}
			for _, want := range c.want {
				if !strings.Contains(p.Reviews[0].Body, want) {
					t.Errorf("the body does not say %q:\n%s", want, p.Reviews[0].Body)
				}
			}
			if !sameFiles(before, w.files) {
				t.Error("the run changed the registry it read")
			}
			w.apply(p.Reviews[0].Files)
			if err := w.tree().Check(w.now); err != nil {
				t.Errorf("merged, the registry does not hold: %v", err)
			}
		})
	}
}

// TestRotations: a key its owner changed goes on by itself, as often as he changes it.
func TestRotations(t *testing.T) {
	w, a := listed(t, nil)
	b := newAuthor("acme/other", 2, 100).release(t, "acme/other", "1.0.0", "acme", nil)
	w.merge(b)
	first := rotationOf(t, "acme", "acme", "acme2", 1)
	straight := func(name string, authors ...*author) {
		t.Helper()
		if p := w.merge(authors...); len(p.Reviews) != 0 || len(p.Commit) == 0 {
			t.Fatalf("%s: %d files, %d reviews: %s", name, len(p.Commit), len(p.Reviews), p.text())
		}
	}
	// The second addon of the author still has the release the old key signed.
	straight("a rotation", a.release(t, "acme/shop", "1.1.0", "acme2", nil, first), b)
	if p := w.tree().publishers["acme"]; p.Key != textOf("acme2") || len(p.Rotations) != 1 || p.OwnerID != 100 {
		t.Fatalf("after a rotation: %+v", p)
	}
	straight("the same rotation again", a.release(t, "acme/shop", "1.2.0", "acme2", nil, first),
		b.release(t, "acme/other", "1.1.0", "acme2", nil, first))
	straight("a second rotation", a.release(t, "acme/shop", "1.3.0", "acme3", nil, rotationOf(t, "acme", "acme2", "acme3", 2)))
	if p := w.tree().publishers["acme"]; p.Key != textOf("acme3") || len(p.Rotations) != 2 {
		t.Fatalf("after two rotations: %+v", p)
	}
	if got := w.tree().listings["acme/shop"].Versions; len(got) != 4 {
		t.Fatalf("versions of all three keys stay: %+v", got)
	}

	p := w.run(b.release(t, "acme/other", "1.2.0", "acme2", nil, first))
	if len(p.Commit)+len(p.Reviews) != 0 || !strings.Contains(p.text(), "a key the publisher has left") {
		t.Errorf("a new version by the key that was left: %s", p.text())
	}
	p = w.run(a.release(t, "acme/shop", "1.4.0", "acme4", nil, rotationOf(t, "acme", "acme3", "acme4", 1)))
	if len(p.Commit)+len(p.Reviews) != 0 {
		t.Errorf("a seq that goes back is taken, with another addon of the publisher: %s", p.text())
	}
}

// TestRotationNotTaken: one that goes back in its seq, or comes from a key that is revoked, is none.
func TestRotationNotTaken(t *testing.T) {
	w, a := listed(t, nil)
	w.merge(a.release(t, "acme/shop", "1.1.0", "acme2", nil, rotationOf(t, "acme", "acme", "acme2", 5)))
	p := w.run(a.release(t, "acme/shop", "1.2.0", "acme3", nil, rotationOf(t, "acme", "acme2", "acme3", 5)))
	if len(p.Commit) != 0 || len(p.Reviews) != 1 || !strings.Contains(p.Reviews[0].Body, "seq 5 after 5") {
		t.Errorf("a seq that does not grow: %d files, %+v", len(p.Commit), p.Reviews)
	}

	w.revoke(`{"keys": [{"fp": "` + fpOf("acme2") + `", "reason": "a leak", "at": "2027-03-04T00:00:00Z"}], "refs": [], "min_safe": {}, "versions": []}`)
	p = w.run(a.release(t, "acme/shop", "1.2.0", "mallory", nil, rotationOf(t, "acme", "acme2", "mallory", 6)))
	if len(p.Commit) != 0 || len(p.Reviews) != 1 || !strings.Contains(p.Reviews[0].Body, "is revoked") {
		t.Fatalf("from a revoked key: %d files, %+v", len(p.Commit), p.Reviews)
	}
	w.apply(p.Reviews[0].Files)
	tree := w.tree()
	if got := tree.publishers["acme"]; got.Key != textOf("mallory") || len(got.Rotations) != 0 {
		t.Errorf("a new key begins a new chain: %+v", got)
	}
	if got := tree.listings["acme/shop"].Versions; len(got) != 1 || got[0].Version != "1.2.0" {
		t.Errorf("versions of a chain that is over: %+v", got)
	}
	if err := tree.Check(w.now); err != nil {
		t.Error(err)
	}
}
