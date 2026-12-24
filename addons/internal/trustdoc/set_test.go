package trustdoc

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addontrust"
)

var testNow = time.Date(2027, 3, 1, 12, 0, 0, 0, time.UTC)

// testKey is a key of the tests alone: anybody can make it from its name.
func testKey(name string) ed25519.PrivateKey {
	seed := sha256.Sum256([]byte("marketplace test key: " + name))
	return ed25519.NewKeyFromSeed(seed[:])
}

func textOf(key ed25519.PrivateKey) string { return KeyText(PublicOf(key)) }

func fpOf(key ed25519.PrivateKey) string { return addontrust.Fingerprint(PublicOf(key)) }

// testManifest signs a manifest of a version and gives its line of the doc.
func testManifest(t *testing.T, ref, version string, key ed25519.PrivateKey) (Signed, Version) {
	t.Helper()
	ns, name := splitRef(ref)
	template := fmt.Sprintf(`{"manifest": 3, "ref": %q, "version": %q, "name": {"en": "Addon %s"}, "description": {"en": "For the tests"},
  "source": {"repo": "github.com/%s", "commit": %q}, "publisher": {"ns": %q, "key": %q}, "engines": {"addon-api": ">=3.0 <4"},
  "runtime": {"type": "container", "image": "ghcr.io/%s", "digest": %q}}`, ref, version, name, ref, ZeroCommit, ns, ZeroKey, ref, ZeroDigest)
	body, m, err := Fill([]byte(template), Build{Digest: "sha256:" + SHA256([]byte(ref+version)), Commit: SHA256([]byte(version))[:40], Key: textOf(key)})
	if err != nil {
		t.Fatal(err)
	}
	signed, err := SignManifest(body, key)
	if err != nil {
		t.Fatal(err)
	}
	return signed, NewVersion(signed, m, Time(testNow))
}

// testRotation signs the change of a publisher's key from old to next.
func testRotation(t *testing.T, ns string, old, next ed25519.PrivateKey, seq int64) Signed {
	t.Helper()
	body, err := json.Marshal(RotateDoc{Format: 3, NS: ns, OldFP: fpOf(old), NewKey: textOf(next), Seq: seq, At: Time(testNow)})
	if err != nil {
		t.Fatal(err)
	}
	signed, err := sign(addontrust.ContextPublisherRotate, old, body)
	if err != nil {
		t.Fatal(err)
	}
	return signed
}

// testDraft is a catalog of one addon whose publisher has changed his key twice, with a version of
// each key.
func testDraft(t *testing.T) Draft {
	t.Helper()
	keys := []ed25519.PrivateKey{testKey("first"), testKey("second"), testKey("third")}
	p := NewPublisher(OfficialNS, textOf(keys[0]))
	d := Draft{TimestampKeys: []string{textOf(testKey("freshness"))}, Publishers: map[string]Publisher{}, Manifests: Files{}}
	doc := Addon{Ref: "getmikan/telegram", MinSafe: "3.0.1", Revoked: []RevokedVersion{{Version: "3.0.0", Reason: "a test", At: Time(testNow)}}}
	for i, key := range keys {
		if i > 0 {
			var err error
			if p, err = p.Rotate(testRotation(t, OfficialNS, keys[i-1], key, int64(i)), testNow); err != nil {
				t.Fatal(err)
			}
		}
		signed, v := testManifest(t, doc.Ref, fmt.Sprintf("3.0.%d", i), key)
		d.Put(signed)
		doc.Versions = append(doc.Versions, v)
	}
	d.Addons, d.Publishers[OfficialNS] = []Addon{doc}, p
	return d
}

func publish(t *testing.T, d Draft) Files {
	t.Helper()
	files, err := Catalog.Publish(d, 7, testKey("catalog"), testNow)
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func openCatalog(files Files) (*Set, error) {
	return Catalog.OpenSet(files, PublicOf(testKey("catalog")), testNow)
}

// TestOneDraftOneRelease: the same draft at the same time gives the same bytes, and it reads back.
func TestOneDraftOneRelease(t *testing.T) {
	files := publish(t, testDraft(t))
	if again := publish(t, testDraft(t)); !maps.EqualFunc(files, again, slices.Equal[[]byte]) {
		t.Error("two runs of one draft gave other bytes")
	}
	set, err := openCatalog(files)
	if err != nil {
		t.Fatal(err)
	}
	if e := set.Root.Addons[0]; set.Root.Seq != 7 || e.IID != "telegram" || e.Summary.Version != "3.0.2" || len(set.Publishers[OfficialNS].Rotations) != 2 {
		t.Errorf("root %d, entry %+v", set.Root.Seq, e)
	}
	if want := 2 + 1 + 1 + 3*2; len(files) != want {
		t.Errorf("%d files, want %d", len(files), want)
	}
}

// TestEveryFileCounts: one changed byte in any file of a release, or a file less, refuses it.
func TestEveryFileCounts(t *testing.T) {
	files := publish(t, testDraft(t))
	for name, body := range files {
		spoiled := maps.Clone(files)
		spoiled[name] = slices.Clone(body)
		spoiled[name][len(body)/2] ^= 1
		if _, err := openCatalog(spoiled); err == nil {
			t.Errorf("%s: taken with another byte in it", name)
		}
		delete(spoiled, name)
		if _, err := openCatalog(spoiled); err == nil {
			t.Errorf("%s: not missed", name)
		}
	}
	files[VersionFile(strings.Repeat("a", 64))] = []byte("{}")
	set, err := openCatalog(files)
	if err != nil {
		t.Fatal(err)
	}
	if err := set.CheckOnly(files); err == nil {
		t.Error("a file nothing leads to was not noticed")
	}
}

// TestPublishRefuses: what a server would refuse does not come out signed.
func TestPublishRefuses(t *testing.T) {
	other, otherVersion := testManifest(t, "getmikan/telegram", "3.0.3", testKey("stranger"))
	foreign, foreignVersion := testManifest(t, "acme/telegram", "3.0.3", testKey("third"))
	for name, change := range map[string]func(*Draft){
		"no key of the freshness": func(d *Draft) { d.TimestampKeys = nil },
		"a key of the freshness twice": func(d *Draft) {
			d.TimestampKeys = append(d.TimestampKeys, d.TimestampKeys[0])
		},
		"a version by a stranger's key": func(d *Draft) {
			d.Put(other)
			d.Addons[0].Versions = append(d.Addons[0].Versions, otherVersion)
		},
		"a manifest of another addon": func(d *Draft) {
			d.Put(foreign)
			d.Addons[0].Versions = append(d.Addons[0].Versions, foreignVersion)
		},
		"a version twice":              func(d *Draft) { d.Addons[0].Versions = append(d.Addons[0].Versions, d.Addons[0].Versions[0]) },
		"another digest":               func(d *Draft) { d.Addons[0].Versions[0].Digest = "sha256:" + strings.Repeat("a", 64) },
		"another commit":               func(d *Draft) { d.Addons[0].Versions[0].Source.Commit = strings.Repeat("a", 40) },
		"an addon twice":               func(d *Draft) { d.Addons = append(d.Addons, d.Addons[0]) },
		"another namespace":            func(d *Draft) { d.Addons[0].Ref = "acme/telegram" },
		"no version":                   func(d *Draft) { d.Addons[0].Versions = nil },
		"a day of no month":            func(d *Draft) { d.Addons[0].Revoked[0].At = "2027-02-30T00:00:00Z" },
		"a manifest too much":          func(d *Draft) { d.Put(other) },
		"a repository of the registry": func(d *Draft) { d.Addons[0].Repo = "github.com/getmikan/telegram" },
	} {
		d := testDraft(t)
		change(&d)
		if _, err := Catalog.Publish(d, 7, testKey("catalog"), testNow); err == nil {
			t.Errorf("%s: published", name)
		}
	}
	if _, err := Catalog.Publish(testDraft(t), 0, testKey("catalog"), testNow); err == nil {
		t.Error("seq 0: published")
	}
}

// TestOpenRootRefuses: a root of the wrong key, kind, form, term or size.
func TestOpenRootRefuses(t *testing.T) {
	good := Root{Format: 3, Seq: 1, Expires: Time(testNow.Add(180 * day)), TimestampKeys: []string{textOf(testKey("freshness"))}, Addons: []Entry{}}
	signedAs := func(ctx addontrust.Context, key string, body []byte) Signed {
		s, err := sign(ctx, testKey(key), body)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	encoded := func(change func(*Root)) []byte {
		r := good
		change(&r)
		body, err := encode(r)
		if err != nil {
			t.Fatal(err)
		}
		return body
	}
	body := encoded(func(*Root) {})
	ctx := addontrust.ContextCatalogIndex
	open := func(s Signed) error {
		_, err := Catalog.OpenRoot(s, PublicOf(testKey("catalog")), testNow)
		return err
	}
	if err := open(signedAs(ctx, "catalog", body)); err != nil {
		t.Fatal(err)
	}
	for name, s := range map[string]Signed{
		"another key":      signedAs(ctx, "stranger", body),
		"another kind":     signedAs(addontrust.ContextCommunityIndex, "catalog", body),
		"181 days":         signedAs(ctx, "catalog", encoded(func(r *Root) { r.Expires = Time(testNow.Add(181 * day)) })),
		"another format":   signedAs(ctx, "catalog", encoded(func(r *Root) { r.Format = 4 })),
		"over 1 MiB":       signedAs(ctx, "catalog", append(slices.Clone(body), strings.Repeat(" ", docMax)...)),
		"a field twice":    signedAs(ctx, "catalog", []byte(strings.Replace(string(body), `"seq": 1,`, `"seq": 1, "Seq": 2,`, 1))),
		"an unknown field": signedAs(ctx, "catalog", []byte(strings.Replace(string(body), `"seq": 1,`, `"seq": 1, "note": "",`, 1))),
		"a null":           signedAs(ctx, "catalog", []byte(strings.Replace(string(body), `"seq": 1,`, `"seq": 1, "revoked_refs": null,`, 1))),
		"no signature":     {Body: body},
	} {
		if err := open(s); err == nil {
			t.Errorf("%s: taken", name)
		}
	}
}

// TestTimestamp: a freshness is of one root, by a key that root names, for seven days at most.
func TestTimestamp(t *testing.T) {
	set, err := openCatalog(publish(t, testDraft(t)))
	if err != nil {
		t.Fatal(err)
	}
	signed, err := SignTimestamp(set.Root, set.RootSHA256, testKey("freshness"), testNow)
	if err != nil {
		t.Fatal(err)
	}
	if stamp, err := OpenTimestamp(set.Root, set.RootSHA256, signed, testNow); err != nil || stamp.Seq != testNow.Unix() || stamp.IndexSeq != 7 {
		t.Fatalf("%+v, %v", stamp, err)
	}
	if _, err := SignTimestamp(set.Root, set.RootSHA256, testKey("stranger"), testNow); err == nil {
		t.Error("signed by a key the root does not name")
	}
	if _, err := SignTimestamp(set.Root, set.RootSHA256, testKey("freshness"), testNow.Add(181*day)); err == nil {
		t.Error("signed for a root that has ended")
	}
	stamp := func(change func(*Timestamp)) Signed {
		s := Timestamp{Format: 3, Seq: testNow.Unix(), Expires: Time(testNow.Add(7 * day)), IndexSeq: 7, IndexSHA256: set.RootSHA256}
		change(&s)
		body, err := encode(s)
		if err != nil {
			t.Fatal(err)
		}
		signed, err := sign(addontrust.ContextCatalogTimestamp, testKey("freshness"), body)
		if err != nil {
			t.Fatal(err)
		}
		return signed
	}
	for name, change := range map[string]func(*Timestamp){
		"eight days":       func(s *Timestamp) { s.Expires = Time(testNow.Add(8 * day)) },
		"ended":            func(s *Timestamp) { s.Expires = Time(testNow.Add(-time.Second)) },
		"ahead of now":     func(s *Timestamp) { s.Seq = testNow.Add(2 * time.Hour).Unix() },
		"another root":     func(s *Timestamp) { s.IndexSHA256 = strings.Repeat("a", 64) },
		"another root seq": func(s *Timestamp) { s.IndexSeq = 6 },
	} {
		if _, err := OpenTimestamp(set.Root, set.RootSHA256, stamp(change), testNow); err == nil {
			t.Errorf("%s: taken", name)
		}
	}
}

// TestRotate: a chain goes on only from the key it has now, forward and to a key it never had.
func TestRotate(t *testing.T) {
	first, second, third := testKey("first"), testKey("second"), testKey("third")
	p, err := NewPublisher("acme", textOf(first)).Rotate(testRotation(t, "acme", first, second, 5), testNow)
	if err != nil {
		t.Fatal(err)
	}
	if err := p.signs(PublicOf(first)); err != nil {
		t.Errorf("the key before the rotation: %v", err)
	}
	if err := p.signs(PublicOf(third)); err == nil {
		t.Error("a stranger's key is the publisher's")
	}
	forged := testRotation(t, "acme", second, third, 6)
	forged.Sig = testRotation(t, "acme", third, third, 6).Sig
	for name, s := range map[string]Signed{
		"the same once more":   testRotation(t, "acme", first, second, 5),
		"from an older key":    testRotation(t, "acme", first, third, 6),
		"back to the first":    testRotation(t, "acme", second, first, 6),
		"with the seq it had":  testRotation(t, "acme", second, third, 5),
		"of another publisher": testRotation(t, "other", second, third, 6),
		"signed by a stranger": forged,
	} {
		if _, err := p.Rotate(s, testNow); err == nil {
			t.Errorf("%s: taken", name)
		}
	}
	spoiled := p
	spoiled.Rotations = []Rotation{{Doc: p.Rotations[0].Doc, Sig: base64.StdEncoding.EncodeToString(make([]byte, 64))}}
	if err := spoiled.signs(PublicOf(first)); err == nil {
		t.Error("the first key passes though it did not sign its rotation")
	}
}

// TestRegistry: the registry's docs name the repository and its owner, and lead to no payment
// provider and to none of getmikan.
func TestRegistry(t *testing.T) {
	key := testKey("acme")
	draft := func(ref string) Draft {
		signed, v := testManifest(t, ref, "1.0.0", key)
		p := NewPublisher(Namespace(ref), textOf(key))
		p.OwnerID = 42
		d := Draft{Publishers: map[string]Publisher{p.NS: p}, Manifests: Files{},
			Addons: []Addon{{Ref: ref, Versions: []Version{v}, Repo: "github.com/" + ref, RepoID: 7, OwnerID: 42}}}
		d.Put(signed)
		return d
	}
	files, err := Registry.Publish(draft("acme/referrals"), 1, testKey("registry"), testNow)
	if err != nil {
		t.Fatal(err)
	}
	set, err := Registry.OpenSet(files, PublicOf(testKey("registry")), testNow)
	if err != nil {
		t.Fatal(err)
	}
	if set.Root.Expires != Time(testNow.Add(7*day)) || set.Root.Addons[0].Tier != "community" || set.Publishers["acme"].OwnerID != 42 {
		t.Errorf("%+v", set.Root)
	}
	if _, err := Registry.Publish(draft("getmikan/telegram"), 1, testKey("registry"), testNow); err == nil {
		t.Error("the registry took an addon of getmikan")
	}
	if _, err := Catalog.OpenSet(files, PublicOf(testKey("registry")), testNow); err == nil {
		t.Error("the registry's root passed for the catalog's")
	}
}
