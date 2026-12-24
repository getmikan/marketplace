package main

import (
	"bytes"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"go/parser"
	"go/token"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addontrust"

	"github.com/getmikan/marketplace/addons/internal/trustdoc"
)

// TestReleases follows the catalog from nothing to its third release.
func TestReleases(t *testing.T) {
	w := newWorld(t)
	if p, err := w.plan(); err != nil || p.Published || p.Release || len(p.Build) != 0 {
		t.Fatalf("v3 comes out before anybody asked: %+v, %v", p, err)
	}
	p := w.release("-first")
	if len(p.Build) != 2 || p.Build[0].Dockerfile != "tools/telegram/Dockerfile" || p.Build[1].Dockerfile != "payments/Dockerfile" {
		t.Errorf("images of the first release: %+v", p.Build)
	}
	set := w.set()
	bot, adapter := set.Addons["getmikan/telegram"], set.Addons["getmikan/yookassa"]
	if set.Root.Seq != 1 || bot.AutoInstall == nil || adapter.AutoInstall != nil {
		t.Errorf("root %+v, bot %+v", set.Root, bot)
	}
	if bot.Versions[0].Source.Commit != botCommit || adapter.Versions[0].Source.Commit != testCommit {
		t.Errorf("built from %+v and %+v", bot.Versions[0].Source, adapter.Versions[0].Source)
	}
	if p, err := w.plan(); err != nil || !p.Published || p.Release {
		t.Fatalf("nothing has changed: %+v, %v", p, err)
	}

	first := w.files(w.prev)
	w.adapter("yookassa", "3.0.1")
	w.now = w.now.Add(24 * time.Hour)
	if p := w.release(); len(p.Build) != 1 || p.Build[0].ID != "yookassa" {
		t.Errorf("images of the second release: %+v", p.Build)
	}
	set = w.set()
	if list := set.Addons["getmikan/yookassa"].Versions; set.Root.Seq != 2 || len(list) != 2 || list[0].Version != "3.0.1" {
		t.Errorf("root %d, versions %+v", set.Root.Seq, list)
	}
	second := w.files(w.prev)
	for name, body := range first {
		if strings.HasPrefix(name, "manifest.") && !bytes.Equal(body, second[name]) {
			t.Errorf("%s of the first release is not the same in the second", name)
		}
	}

	w.write(revokedFile, `{"keys": [], "refs": [], "min_safe": {"getmikan/yookassa": "3.0.1"},
		"versions": [{"ref": "getmikan/yookassa", "version": "3.0.0", "reason": "a leak", "at": "2027-03-02T00:00:00Z"}]}`)
	if p := w.release(); len(p.Build) != 0 {
		t.Errorf("a revocation built %+v", p.Build)
	}
	if doc := w.set().Addons["getmikan/yookassa"]; doc.MinSafe != "3.0.1" || len(doc.Revoked) != 1 {
		t.Errorf("%+v", doc)
	}
}

// TestSameRelease: with one clock a release has the same bytes every time.
func TestSameRelease(t *testing.T) {
	w := newWorld(t)
	p, err := w.plan("-first")
	if err != nil {
		t.Fatal(err)
	}
	var dists []trustdoc.Files
	for range 2 {
		if _, err := w.build(p); err != nil {
			t.Fatal(err)
		}
		if _, err := w.stamp("-approved", fmt.Sprintf("1:%s", trustdoc.SHA256(w.files(w.dist)[trustdoc.RootFile]))); err != nil {
			t.Fatal(err)
		}
		dists = append(dists, w.files(w.dist))
	}
	if !maps.EqualFunc(dists[0], dists[1], bytes.Equal) {
		t.Error("two builds of one plan differ")
	}
}

// TestPlanRefuses: what must not come out is refused while no image is built and no key is near.
func TestPlanRefuses(t *testing.T) {
	const noRevocations = `"keys": [], "refs": [], "versions": [], "min_safe": {}`
	for name, c := range map[string]struct {
		change func(*world)
		want   string
	}{
		"other bytes of a version": {func(w *world) {
			w.write("payments/yookassa/"+trustdoc.ManifestFile, strings.Replace(
				template("getmikan/yookassa", "3.0.0", marketplaceRepo, "ghcr.io/getmikan/adapter-yookassa"), "For the tests", "Changed", 1))
		}, "a change needs a new version"},
		"the bot from another commit": {func(w *world) { w.bot("3.0.0", testCommit) }, "a change needs a new version"},
		"an older version":            {func(w *world) { w.adapter("yookassa", "2.9.0") }, "not newer than 3.0.0"},
		"a version of another build":  {func(w *world) { w.adapter("yookassa", "3.0.0+1") }, "not newer than 3.0.0"},
		"changed code":                {func(w *world) { w.changed = []string{"README.md", "internal/provider/money.go"} }, "raise the version"},
		"an addon that is gone": {func(w *world) {
			if err := os.RemoveAll(filepath.Join(w.dir, "payments")); err != nil {
				w.t.Fatal(err)
			}
		}, "getmikan/yookassa is published and not in the repository"},
		"a revocation of no version": {func(w *world) {
			w.write(revokedFile, `{"keys": [], "refs": [], "min_safe": {},
				"versions": [{"ref": "getmikan/yookassa", "version": "3.0.7", "reason": "a typo", "at": "2027-03-02T00:00:00Z"}]}`)
		}, "3.0.7 has never been published"},
		"a revocation of no addon": {func(w *world) {
			w.write(revokedFile, `{"keys": [], "refs": [], "versions": [], "min_safe": {"getmikan/yokassa": "3.0.0"}}`)
		}, "the catalog has no getmikan/yokassa"},
		"a typo in refs": {func(w *world) {
			w.write(revokedFile, `{"keys": [], "versions": [], "min_safe": {},
				"refs": [{"ref": "getmikan/yokassa", "reason": "a leak", "at": "2027-03-02T00:00:00Z"}]}`)
		}, "refs: the catalog has never had getmikan/yokassa"},
		"a min_safe nobody has": {func(w *world) {
			w.write(revokedFile, `{"keys": [], "refs": [], "versions": [], "min_safe": {"getmikan/yookassa": "3.0.1"}}`)
		}, "nobody could run any"},
		"the revoked key of the publisher": {func(w *world) {
			w.write(revokedFile, fmt.Sprintf(`{"keys": [{"fp": %q, "reason": "a leak", "at": "2027-03-02T00:00:00Z"}], "refs": [], "versions": [], "min_safe": {}}`,
				fingerprint(textOf("getmikan"))))
		}, "every one of them would stop"},
		"a field it does not know": {func(w *world) { w.write(revokedFile, `{`+noRevocations+`, "note": ""}`) }, "unknown field"},
		"no key of the freshness":  {func(w *world) { w.write(timestampKeysFile, `{"timestamp_keys": []}`) }, "names no key yet"},
		"the catalog's key online": {func(w *world) {
			w.write(timestampKeysFile, fmt.Sprintf(`{"timestamp_keys": [%q]}`, textOf("catalog")))
		}, "needs a key of its own"},
		"no floor": {func(w *world) { w.write(floorFile, `{"seq": 0, "sha256": ""}`) }, "names no root yet"},
		"an old root put back": {func(w *world) {
			old := w.prev
			w.adapter("yookassa", "3.0.1")
			w.release()
			w.prev = old
		}, "an old one put back"},
		"another root under its seq": {func(w *world) { w.write(floorFile, `{"seq": 1, "sha256": "`+strings.Repeat("a", 64)+`"}`) }, "is not the one of"},
		"a last release without v3":  {func(w *world) { w.prev = w.t.TempDir() }, "not here whole"},
		"a spoiled signature": {func(w *world) {
			sig := filepath.Join(w.prev, trustdoc.RootFile+trustdoc.SigSuffix)
			if err := os.WriteFile(sig, w.files(w.prev)[trustdoc.TimestampFile+trustdoc.SigSuffix], 0o644); err != nil {
				w.t.Fatal(err)
			}
		}, "the signature does not hold"},
	} {
		w := released(t)
		c.change(w)
		_, err := w.plan()
		refused(t, name, err, c.want)
	}
	w := released(t)
	_, err := w.plan("-first")
	refused(t, "-first once more", err, "already")
}

// TestPlanSinceTheBuild: an adapter is compared with the commit it was built from, whatever has been
// released since, and the bot, whose commit is of another repository, with the last tag.
func TestPlanSinceTheBuild(t *testing.T) {
	w := released(t)
	w.bases = nil
	if _, err := w.plan(); err != nil {
		t.Fatal(err)
	}
	slices.Sort(w.bases)
	if want := []string{testCommit, "catalog-1"}; !slices.Equal(w.bases, want) {
		t.Errorf("changes since %q, want %q", w.bases, want)
	}
}

// TestCopy: a release in which nothing of v3 changes has the bytes of the last one, whatever state
// addons/ is in, and the freshness is left to the next job.
func TestCopy(t *testing.T) {
	w := released(t)
	last := w.files(w.prev)
	for _, name := range []string{trustdoc.TimestampFile, trustdoc.TimestampFile + trustdoc.SigSuffix} {
		if last[name] == nil {
			t.Fatalf("the last release has no %s", name)
		}
		delete(last, name)
	}
	stray := filepath.Join(w.prev, trustdoc.VersionFile(strings.Repeat("a", 64)))
	if err := os.WriteFile(stray, []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	w.write("payments/yookassa/"+trustdoc.ManifestFile, "no manifest")
	want := floor{Seq: 1, SHA256: trustdoc.SHA256(last[trustdoc.RootFile])}
	for _, line := range []string{fmt.Sprintf(`{"seq": 1, "sha256": %q}`, want.SHA256), `{"seq": 0, "sha256": ""}`} {
		w.write(floorFile, line)
		if root, err := w.carry(); err != nil || root != want {
			t.Errorf("floor %s: root %+v, %v", line, root, err)
		} else if !maps.EqualFunc(w.files(w.dist), last, bytes.Equal) {
			t.Errorf("floor %s: the files are not those of the last release", line)
		}
	}
}

func TestCopyRefuses(t *testing.T) {
	for name, c := range map[string]struct {
		change func(*world)
		want   string
	}{
		"nothing to copy":        {func(w *world) { w.prev = w.t.TempDir() }, "has no catalog of v3"},
		"a root below the floor": {func(w *world) { w.write(floorFile, `{"seq": 2, "sha256": "`+strings.Repeat("a", 64)+`"}`) }, "an old one put back"},
		"a second root nobody put into the floor": {func(w *world) {
			w.adapter("yookassa", "3.0.1")
			w.release()
			w.write(floorFile, `{"seq": 0, "sha256": ""}`)
		}, "names no root yet"},
		"a file that is missing": {func(w *world) {
			doc := w.set().Addons["getmikan/yookassa"]
			if err := os.Remove(filepath.Join(w.prev, trustdoc.VersionFile(doc.Newest().ManifestSHA256))); err != nil {
				w.t.Fatal(err)
			}
		}, "is missing"},
	} {
		w := released(t)
		c.change(w)
		_, err := w.carry()
		refused(t, name, err, c.want)
	}
	w := newWorld(t)
	_, err := w.carry()
	refused(t, "a catalog that never came out", err, "has no catalog of v3")
}

// TestReadTreeRefuses: a package that no build could publish.
func TestReadTreeRefuses(t *testing.T) {
	const image = "ghcr.io/getmikan/adapter-yookassa"
	manifest := "payments/yookassa/" + trustdoc.ManifestFile
	good := template("getmikan/yookassa", "3.0.0", marketplaceRepo, image)
	for name, c := range map[string]struct {
		file, body, want string
	}{
		"no zeros of the key":     {manifest, strings.Replace(good, trustdoc.ZeroKey, textOf("getmikan"), 1), "publisher.key stand in the template 0 times"},
		"another directory":       {"payments/yokassa/" + trustdoc.ManifestFile, good, "the directory says getmikan/yokassa"},
		"another image":           {manifest, strings.Replace(good, image, "ghcr.io/getmikan/yookassa", 1), "not a container of the image"},
		"another repository":      {manifest, strings.Replace(good, marketplaceRepo, "github.com/acme/marketplace", 1), "it is built from " + marketplaceRepo},
		"a tool with its name":    {"tools/yookassa/" + trustdoc.ManifestFile, strings.Replace(good, "adapter-", "tool-", 1), "is payments/yookassa already"},
		"a branch for the commit": {"tools/telegram/" + sourceFile, `{"repo": "github.com/Miroshka000/mikan", "commit": "dev", "version": "3.0.0"}`, "hex digits of a commit"},
		"the bot of a fork":       {"tools/telegram/" + sourceFile, `{"repo": "github.com/acme/mikan", "commit": "` + botCommit + `", "version": "3.0.0"}`, "repo is github.com/acme/mikan"},
		"another version":         {"tools/telegram/" + sourceFile, `{"repo": "github.com/Miroshka000/mikan", "commit": "` + botCommit + `", "version": "3.0.1"}`, "the manifest of 3.0.0"},
		"a key of zeros":          {timestampKeysFile, `{"timestamp_keys": ["` + trustdoc.ZeroKey + `"]}`, "small order"},
		"half a floor":            {floorFile, `{"seq": 3, "sha256": ""}`, "want the seq of a root"},
	} {
		w := newWorld(t)
		w.write(c.file, c.body)
		_, err := w.plan()
		refused(t, name, err, c.want)
	}
}

// TestBuildRefuses: the build trusts neither the plan nor the digests more than the tree.
func TestBuildRefuses(t *testing.T) {
	for name, c := range map[string]struct {
		change func(*world, *plan) []string
		want   string
	}{
		"no digest":         {func(w *world, p *plan) []string { p.Build = nil; return nil }, "no digest"},
		"a digest too much": {func(*world, *plan) []string { return []string{"-digest", "telegram=" + digest("telegram", "3.0.0")} }, "the plan does not have"},
		"a digest of zeros": {func(w *world, p *plan) []string {
			p.Build = nil
			return []string{"-digest", "yookassa=" + trustdoc.ZeroDigest}
		}, "of an image"},
		"a tree of later": {func(w *world, p *plan) []string { w.adapter("yookassa", "3.0.2"); return nil }, "of another commit"},
		"no plan of release": {func(w *world, _ *plan) []string {
			w.write("plan.json", `{"published": true, "first": false, "release": false, "reasons": [], "build": []}`)
			return nil
		}, "no release of v3"},
		"another catalog key": {func(w *world, _ *plan) []string { w.env[catalogSecret] = pemOf(w.t, "stranger"); return nil }, "the catalog's key is"},
		"another publisher":   {func(w *world, _ *plan) []string { w.env[publisherSecret] = pemOf(w.t, "stranger"); return nil }, "comes with a rotation"},
		"one key for both":    {func(w *world, _ *plan) []string { w.env[publisherSecret] = w.env[catalogSecret]; return nil }, "the two must differ"},
		"no key":              {func(w *world, _ *plan) []string { delete(w.env, publisherSecret); return nil }, publisherSecret + ": it is not set"},
		"no commit":           {func(*world, *plan) []string { return []string{"-commit", trustdoc.ZeroCommit} }, "-commit"},
	} {
		w := released(t)
		w.adapter("yookassa", "3.0.1")
		p, err := w.plan()
		if err != nil {
			t.Fatal(err)
		}
		more := c.change(w, &p)
		_, err = w.build(p, more...)
		refused(t, name, err, c.want)
		if len(w.files(w.dist)) != 0 {
			t.Errorf("%s: files are written", name)
		}
	}
}

// TestRevokeAddon: a line in refs takes an addon out of the catalog, with its directory or without.
func TestRevokeAddon(t *testing.T) {
	w := released(t)
	w.write(revokedFile, `{"keys": [], "versions": [], "min_safe": {},
		"refs": [{"ref": "getmikan/yookassa", "reason": "the provider closed", "at": "2027-03-02T00:00:00Z"}]}`)
	w.release()
	if set := w.set(); set.Root.Lists("getmikan/yookassa") || len(set.Root.RevokedRefs) != 1 {
		t.Errorf("%+v", set.Root)
	}
	if p, err := w.plan(); err != nil || p.Release {
		t.Errorf("released already: %+v, %v", p, err)
	}
}

// TestWindow: the eleventh version puts the first one out, unless servers are sent to it.
func TestWindow(t *testing.T) {
	for minSafe, want := range map[string]string{"": "3.0.1", "3.0.0": "3.0.0"} {
		w := released(t)
		if minSafe != "" {
			w.write(revokedFile, `{"keys": [], "refs": [], "versions": [], "min_safe": {"getmikan/yookassa": "`+minSafe+`"}}`)
		}
		for i := range 10 {
			w.adapter("yookassa", fmt.Sprintf("3.0.%d", i+1))
			w.release()
		}
		list := w.set().Addons["getmikan/yookassa"].Versions
		if len(list) != keepVersions || list[0].Version != "3.0.10" || list[keepVersions-1].Version != want {
			t.Errorf("min_safe %q: %d versions from %s to %s", minSafe, len(list), list[0].Version, list[len(list)-1].Version)
		}
	}
}

// TestRenewal: a root near its end is signed anew, and one past it is still where the next begins.
func TestRenewal(t *testing.T) {
	w := released(t)
	start := w.now
	for days, want := range map[int]bool{119: false, 121: true, 200: true} {
		w.now = start.Add(time.Duration(days) * 24 * time.Hour)
		if p, err := w.plan(); err != nil || p.Release != want {
			t.Errorf("day %d: %+v, %v", days, p, err)
		}
	}
	w.now = start.Add(200 * 24 * time.Hour)
	w.release()
}

// rotate puts the change of the publisher's key into the repository, and the new key into the
// environment.
func (w *world) rotate(from, to string) {
	t := w.t
	t.Helper()
	body, err := json.Marshal(trustdoc.RotateDoc{Format: 3, NS: trustdoc.OfficialNS, OldFP: fingerprint(textOf(from)),
		NewKey: textOf(to), Seq: 1, At: trustdoc.Time(w.now)})
	if err != nil {
		t.Fatal(err)
	}
	sig, err := addontrust.Sign(addontrust.ContextPublisherRotate, testKey(from), body)
	if err != nil {
		t.Fatal(err)
	}
	w.write(trustdoc.RotateFile, string(body))
	w.write(trustdoc.RotateFile+trustdoc.SigSuffix, fmt.Sprintf("%s\n", base64.StdEncoding.EncodeToString(sig)))
	w.env[publisherSecret] = pemOf(t, to)
}

// TestRotatePublisher: a new key of the publisher comes by a rotation, once, and the versions of
// the old one stay.
func TestRotatePublisher(t *testing.T) {
	w := released(t)
	w.rotate("getmikan", "getmikan next")
	w.env[publisherSecret] = pemOf(t, "getmikan")
	p, err := w.plan()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.build(p); err == nil {
		t.Error("the old key signs after its rotation")
	}
	w.env[publisherSecret] = pemOf(t, "getmikan next")
	w.release()
	w.adapter("yookassa", "3.0.1")
	w.release()
	if set := w.set(); len(set.Publishers[trustdoc.OfficialNS].Rotations) != 1 || len(set.Addons["getmikan/yookassa"].Versions) != 2 {
		t.Errorf("%+v", set.Publishers)
	}
}

// TestRevokeFormerKey: the key the publisher has left is revoked only once every addon has a version
// of the new one, for servers stop whatever the revoked key has signed.
func TestRevokeFormerKey(t *testing.T) {
	w := released(t)
	w.rotate("getmikan", "getmikan next")
	w.release()
	w.write(revokedFile, fmt.Sprintf(`{"keys": [{"fp": %q, "reason": "a leak", "at": "2027-03-02T00:00:00Z"}], "refs": [], "versions": [], "min_safe": {}}`,
		fingerprint(textOf("getmikan"))))
	w.adapter("yookassa", "3.0.1")
	_, err := w.plan()
	refused(t, "the bot has no version of the new key", err, "getmikan/telegram: "+revokedFile+" revokes the key that signed 3.0.0")
	w.bot("3.0.1", botCommit)
	w.release()
	if set := w.set(); len(set.Root.RevokedKeys) != 1 || len(set.Addons["getmikan/telegram"].Versions) != 2 {
		t.Errorf("%+v", set.Root)
	}
}

// TestTimestampRefuses: the online key signs the freshness of an approved root and of no other.
func TestTimestampRefuses(t *testing.T) {
	w := released(t)
	old := w.prev
	w.adapter("yookassa", "3.0.1")
	w.release()
	floorPath := filepath.Join(w.dir, floorFile)
	if f, err := w.stamp("-floor", floorPath); err != nil || f.FloorBehind || f.RootSeq != 2 || f.RootDays != 180 {
		t.Fatalf("%+v, %v", f, err)
	}
	sha256 := w.set().RootSHA256
	for name, c := range map[string]struct {
		change func() []string
		want   string
	}{
		"an old root put back":       {func() []string { w.dist = old; return []string{"-floor", floorPath} }, "an old one put back"},
		"another root than approved": {func() []string { w.dist = old; return []string{"-approved", "2:" + sha256} }, "another one was approved"},
		"a root approved long ago": {func() []string {
			w.dist = old
			return []string{"-approved", "1:" + trustdoc.SHA256(w.files(old)[trustdoc.RootFile]), "-floor", floorPath}
		}, "an old one put back"},
		"a second root before the floor": {func() []string {
			w.write(floorFile, `{"seq": 0, "sha256": ""}`)
			return []string{"-approved", "2:" + sha256, "-floor", floorPath}
		}, "names no root yet"},
		"another one under its seq": {func() []string {
			w.write(floorFile, `{"seq": 2, "sha256": "`+strings.Repeat("a", 64)+`"}`)
			return []string{"-floor", floorPath}
		}, "is not the one of"},
		"no floor": {func() []string { w.write(floorFile, `{"seq": 0, "sha256": ""}`); return []string{"-floor", floorPath} }, "names no root yet"},
		"a key the root does not name": {func() []string {
			w.env[timestampSecret] = pemOf(t, "stranger")
			return []string{"-approved", "2:" + sha256}
		}, "names no key"},
		"no key":                {func() []string { delete(w.env, timestampSecret); return []string{"-approved", "2:" + sha256} }, "it is not set"},
		"nobody approved it":    {func() []string { return nil }, "-floor or -approved"},
		"a root that has ended": {func() []string { w.now = w.now.Add(181 * 24 * time.Hour); return []string{"-approved", "2:" + sha256} }, "it ended at"},
	} {
		dist, now, secret, line := w.dist, w.now, w.env[timestampSecret], readFile(t, floorPath)
		before := w.files(w.prev)
		args := c.change()
		_, err := w.stamp(args...)
		refused(t, name, err, c.want)
		if !maps.EqualFunc(before, w.files(w.prev), bytes.Equal) {
			t.Errorf("%s: files are written", name)
		}
		w.dist, w.now, w.env[timestampSecret] = dist, now, secret
		w.write(floorFile, line)
	}
	w.write(floorFile, `{"seq": 1, "sha256": "`+trustdoc.SHA256(w.files(old)[trustdoc.RootFile])+`"}`)
	if f, err := w.stamp("-floor", floorPath); err != nil || !f.FloorBehind {
		t.Errorf("a newer root than the floor: %+v, %v", f, err)
	}
	if _, err := w.stamp("-approved", "2:"+sha256, "-floor", floorPath); err != nil {
		t.Errorf("the root of the run, above the floor: %v", err)
	}
	w.dist = old
	w.write(floorFile, `{"seq": 0, "sha256": ""}`)
	if _, err := w.stamp("-approved", "1:"+trustdoc.SHA256(w.files(old)[trustdoc.RootFile]), "-floor", floorPath); err != nil {
		t.Errorf("the first root, before the floor names it: %v", err)
	}
}

// TestVerify: a published release is taken whole or not at all.
func TestVerify(t *testing.T) {
	w := released(t)
	for name, body := range w.files(w.prev) {
		file := filepath.Join(w.prev, name)
		spoiled := slices.Clone(body)
		spoiled[len(spoiled)/2] ^= 1
		if err := os.WriteFile(file, spoiled, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := w.verify(w.prev); err == nil {
			t.Errorf("%s: taken with another byte in it", name)
		}
		if err := os.WriteFile(file, body, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	stray := filepath.Join(w.prev, trustdoc.PublisherFile("acme"))
	if err := os.WriteFile(stray, []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	refused(t, "a stray file", w.verify(w.prev), "nothing in the release leads to it")
	if err := os.Remove(stray); err != nil {
		t.Fatal(err)
	}
	w.now = w.now.Add(8 * 24 * time.Hour)
	refused(t, "a freshness of last week", w.verify(w.prev), "it ended at")
	refused(t, "the real key", (command{now: func() time.Time { return w.now }, out: &bytes.Buffer{}}).run([]string{"verify", w.prev}), "the signature does not hold")
}

// TestKeysStaySecret: whatever is wrong with a key, no word of it is in the error.
func TestKeysStaySecret(t *testing.T) {
	good := pemOf(t, "catalog")
	block, _ := pem.Decode([]byte(good))
	body := strings.Split(good, "\n")[1]
	broken := []string{body, strings.Replace(good, "PRIVATE KEY", "EC PRIVATE KEY", 2), strings.Replace(good, body, body[:40], 1),
		string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: append([]byte{0x30, 0x03}, block.Bytes...)})),
		string(testKey("catalog"))}
	for _, name := range []string{catalogSecret, publisherSecret, timestampSecret} {
		w := released(t)
		w.adapter("yookassa", "3.0.1")
		p, err := w.plan()
		if err != nil {
			t.Fatal(err)
		}
		for i, text := range broken {
			w.env[name] = text
			if name == timestampSecret {
				_, err = w.stamp("-floor", filepath.Join(w.dir, floorFile))
			} else {
				_, err = w.build(p)
			}
			refused(t, fmt.Sprintf("%s %d", name, i), err, name)
			if err != nil && (strings.Contains(err.Error(), body[:16]) || strings.Contains(err.Error(), string(testKey("catalog").Seed()))) {
				t.Errorf("%s %d: the key is in the error", name, i)
			}
		}
	}
}

func TestFingerprint(t *testing.T) {
	der, err := x509.MarshalPKIXPublicKey(trustdoc.PublicOf(testKey("getmikan")))
	if err != nil {
		t.Fatal(err)
	}
	pub := pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der})
	var out bytes.Buffer
	if err := (command{in: bytes.NewReader(pub), out: &out}).run([]string{"fingerprint"}); err != nil {
		t.Fatal(err)
	}
	if want := textOf("getmikan") + "\n" + fingerprint(textOf("getmikan")) + "\n"; out.String() != want {
		t.Errorf("%s, want %s", &out, want)
	}
	out.Reset()
	err = (command{in: strings.NewReader(pemOf(t, "getmikan")), out: &out}).run([]string{"fingerprint"})
	refused(t, "a private key", err, "keep the private one to yourself")
	if out.Len() != 0 {
		t.Errorf("printed %s", &out)
	}
}

// TestInputs: what of the tree goes into an image. The adapters may import nothing of the module but
// internal/provider, or a change of the rest would not be seen.
func TestInputs(t *testing.T) {
	adapter := addon{id: "yookassa", dir: "payments/yookassa"}
	tool := addon{id: "telegram", dir: "tools/telegram"}
	for name, want := range map[string][2]bool{
		"payments/yookassa/yookassa.go":              {true, false},
		"payments/yookassa/mikan.addon.json":         {true, false},
		"payments/yookassa/README.md":                {false, false},
		"payments/yookassa/yookassa_test.go":         {false, false},
		"payments/yookassa/testdata/v1/invoice.json": {false, false},
		"payments/yookassa2/main.go":                 {false, false},
		"payments/Dockerfile":                        {true, false},
		"internal/provider/money.go":                 {true, false},
		"internal/provider/providertest/panel.go":    {false, false},
		"internal/trustdoc/root.go":                  {false, false},
		"cmd/catalog/plan.go":                        {false, false},
		"go.mod":                                     {true, false},
		"go.sum":                                     {true, false},
		"tools/telegram/source.json":                 {false, true},
		"tools/telegram/Dockerfile":                  {false, true},
	} {
		if got := [2]bool{adapter.hasInput(name), tool.hasInput(name)}; got != want {
			t.Errorf("%s: adapter, tool = %v, want %v", name, got, want)
		}
	}
	const module = "github.com/getmikan/marketplace/addons/"
	for _, pattern := range []string{"../../payments/*/*.go", "../../internal/provider/*.go"} {
		files, err := filepath.Glob(pattern)
		if err != nil {
			t.Fatal(err)
		}
		for _, file := range files {
			if strings.HasSuffix(file, "_test.go") {
				continue
			}
			parsed, err := parser.ParseFile(token.NewFileSet(), file, nil, parser.ImportsOnly)
			if err != nil {
				t.Fatal(err)
			}
			for _, i := range parsed.Imports {
				if name := strings.Trim(i.Path.Value, `"`); strings.HasPrefix(name, module) && name != module+"internal/provider" {
					t.Errorf("%s imports %s: hasInput knows nothing of it", file, name)
				}
			}
		}
	}
}

// TestTree: the addons of this repository, and the files next to them, are what a build takes.
func TestTree(t *testing.T) {
	if _, err := readTree("../.."); err != nil {
		t.Error(err)
	}
}

// TestGitChanged: the changes since a tag, a file that has moved away among them.
func TestGitChanged(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git here")
	}
	repo := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		if _, err := git(repo, append([]string{"-c", "user.name=test", "-c", "user.email=test@example.com", "-c", "commit.gpgsign=false"}, args...)...); err != nil {
			t.Fatal(err)
		}
	}
	write := func(name, body string) {
		t.Helper()
		file := filepath.Join(repo, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	run("init", "-q", "-b", "main")
	write("addons/internal/provider/money.go", "package provider\n\n// Enough of the same lines for a rename.\n")
	run("add", ".")
	run("commit", "-q", "-m", "one")
	run("tag", "catalog-1")
	write("README.md", "outside\n")
	run("add", ".")
	run("mv", "addons/internal/provider/money.go", "addons/money.go")
	run("commit", "-q", "-m", "two")
	paths, err := gitChanged(filepath.Join(repo, "addons"), "catalog-1")
	if want := []string{"internal/provider/money.go", "money.go"}; err != nil || !slices.Equal(paths, want) {
		t.Errorf("%q, %v, want %q", paths, err, want)
	}
	run("checkout", "-q", "--orphan", "other")
	run("commit", "-q", "-m", "three")
	for name, base := range map[string]string{"a tag of another branch": "catalog-1", "no tag": "catalog-2", "an option": "--all"} {
		if _, err := gitChanged(filepath.Join(repo, "addons"), base); err == nil {
			t.Errorf("%s: taken", name)
		}
	}
}

func readFile(t *testing.T, file string) string {
	t.Helper()
	body, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}
