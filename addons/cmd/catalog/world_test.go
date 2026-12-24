package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/getmikan/marketplace/addons/internal/github"
	"github.com/getmikan/marketplace/addons/internal/trustdoc"
)

const (
	testCommit = "0123456789abcdef0123456789abcdef01234567"
	botCommit  = "89abcdef0123456789abcdef0123456789abcdef"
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

// world is a marketplace with its releases, and the commands over it.
type world struct {
	t       *testing.T
	dir     string // addons/
	prev    string // the last release
	dist    string // the next one
	now     time.Time
	env     map[string]string
	changed []string
	bases   []string // what the changes were asked since
	github  func(token string) *github.Client
}

// newWorld is a marketplace with an adapter and the bot, that has published nothing.
func newWorld(t *testing.T) *world {
	t.Helper()
	w := &world{t: t, dir: t.TempDir(), prev: t.TempDir(), now: time.Date(2027, 3, 1, 12, 0, 0, 0, time.UTC),
		env: map[string]string{catalogSecret: pemOf(t, "catalog"), publisherSecret: pemOf(t, "getmikan"), timestampSecret: pemOf(t, "freshness")}}
	w.adapter("yookassa", "3.0.0")
	w.bot("3.0.0", botCommit)
	w.write(revokedFile, `{"keys": [], "refs": [], "versions": [], "min_safe": {}}`)
	w.write(floorFile, `{"seq": 0, "sha256": ""}`)
	w.write(timestampKeysFile, fmt.Sprintf(`{"timestamp_keys": [%q]}`, textOf("freshness")))
	return w
}

// released is newWorld after its first release.
func released(t *testing.T) *world {
	t.Helper()
	w := newWorld(t)
	w.release("-first")
	return w
}

func (w *world) write(name, body string) {
	w.t.Helper()
	file := filepath.Join(w.dir, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		w.t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(body), 0o644); err != nil {
		w.t.Fatal(err)
	}
}

func template(ref, version, repo, image string) string {
	return fmt.Sprintf(`{
  "manifest": 3, "ref": %q, "version": %q, "name": {"en": %q}, "description": {"en": "For the tests"},
  "source": {"repo": %q, "commit": %q}, "publisher": {"ns": "getmikan", "key": %q},
  "engines": {"addon-api": ">=3.0 <4"}, "runtime": {"type": "container", "image": %q, "digest": %q}
}
`, ref, version, ref, repo, trustdoc.ZeroCommit, trustdoc.ZeroKey, image, trustdoc.ZeroDigest)
}

func (w *world) adapter(id, version string) {
	w.write("payments/"+id+"/"+trustdoc.ManifestFile, template("getmikan/"+id, version, marketplaceRepo, "ghcr.io/getmikan/adapter-"+id))
}

func (w *world) bot(version, commit string) {
	w.write("tools/telegram/"+trustdoc.ManifestFile, template("getmikan/telegram", version, mikanRepo, "ghcr.io/getmikan/tool-telegram"))
	w.write("tools/telegram/"+sourceFile, fmt.Sprintf(`{"repo": %q, "commit": %q, "version": %q}`, mikanRepo, commit, version))
}

// run runs a command and gives what it printed.
func (w *world) run(args ...string) (string, error) {
	var out bytes.Buffer
	err := w.command(&out).run(args)
	return out.String(), err
}

func (w *world) command(out io.Writer) command {
	return command{now: func() time.Time { return w.now }, env: func(name string) string { return w.env[name] }, in: strings.NewReader(""), out: out,
		changed: func(_, base string) ([]string, error) {
			w.bases = append(w.bases, base)
			return w.changed, nil
		}, github: w.github}
}

func (w *world) plan(more ...string) (plan, error) {
	var p plan
	out, err := w.run(append([]string{"plan", "-dir", w.dir, "-key", textOf("catalog"), "-previous", w.prev, "-base", "catalog-1",
		"-out", filepath.Join(w.dir, "plan.json")}, more...)...)
	if err == nil {
		err = json.Unmarshal([]byte(out), &p)
	}
	return p, err
}

func digest(id, version string) string { return "sha256:" + trustdoc.SHA256([]byte(id+version)) }

// build builds the plan of the directory with an image for each one it asks for.
func (w *world) build(p plan, more ...string) (floor, error) {
	w.dist = w.t.TempDir()
	args := []string{"build", "-dir", w.dir, "-key", textOf("catalog"), "-previous", w.prev, "-plan", filepath.Join(w.dir, "plan.json"),
		"-commit", testCommit, "-out", w.dist}
	for _, b := range p.Build {
		args = append(args, "-digest", b.ID+"="+digest(b.ID, b.Version))
	}
	var root floor
	out, err := w.run(append(args, more...)...)
	if err == nil {
		err = json.Unmarshal([]byte(out), &root)
	}
	return root, err
}

// release makes a release as release.yml does and lets the pull request with its floor in.
func (w *world) release(more ...string) plan {
	w.t.Helper()
	p, err := w.plan(more...)
	if err != nil || !p.Release {
		w.t.Fatalf("plan %+v: %v", p, err)
	}
	root, err := w.build(p)
	if err != nil {
		w.t.Fatal(err)
	}
	if _, err := w.stamp("-approved", fmt.Sprintf("%d:%s", root.Seq, root.SHA256)); err != nil {
		w.t.Fatal(err)
	}
	if err := w.verify(w.dist); err != nil {
		w.t.Fatal(err)
	}
	w.prev = w.dist
	w.write(floorFile, fmt.Sprintf(`{"seq": %d, "sha256": %q}`, root.Seq, root.SHA256))
	return p
}

func (w *world) stamp(more ...string) (freshness, error) {
	var f freshness
	out, err := w.run(append([]string{"timestamp", "-key", textOf("catalog"), "-root", filepath.Join(w.dist, trustdoc.RootFile), "-out", w.dist}, more...)...)
	if err == nil {
		err = json.Unmarshal([]byte(out), &f)
	}
	return f, err
}

// carry has the last release go on as it is, and gives the root it says it has.
func (w *world) carry() (floor, error) {
	w.dist = w.t.TempDir()
	var root floor
	out, err := w.run("copy", "-dir", w.dir, "-key", textOf("catalog"), "-previous", w.prev, "-out", w.dist)
	if err == nil {
		err = json.Unmarshal([]byte(out), &root)
	}
	return root, err
}

func (w *world) verify(dir string) error {
	_, err := w.run("verify", "-key", textOf("catalog"), dir)
	return err
}

// set reads the last release.
func (w *world) set() *trustdoc.Set {
	w.t.Helper()
	set, err := trustdoc.Catalog.OpenSet(w.files(w.prev), trustdoc.PublicOf(testKey("catalog")), w.now)
	if err != nil {
		w.t.Fatal(err)
	}
	return set
}

func (w *world) files(dir string) trustdoc.Files {
	w.t.Helper()
	files, err := trustdoc.ReadFiles(dir)
	if err != nil {
		w.t.Fatal(err)
	}
	return files
}

// refused wants err to say want.
func refused(t *testing.T, name string, err error, want string) {
	t.Helper()
	if err == nil {
		t.Errorf("%s: taken", name)
	} else if !strings.Contains(err.Error(), want) {
		t.Errorf("%s: %q does not say %q", name, err, want)
	}
}
