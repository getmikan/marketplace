package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/getmikan/marketplace/addons/internal/trustdoc"
)

// TestReleases follows the registry from nothing to its fourth release.
func TestReleases(t *testing.T) {
	w := newWorld(t)
	w.publish("-first")

	w.release(1, "acme/shop", "1.0.0", "")
	if out, err := w.sync(); err != nil || len(w.pulls) != 1 || w.main != "" {
		t.Fatalf("a new addon: %d pull requests, main %q, %v\n%s", len(w.pulls), w.main, err, out)
	}
	w.put()
	if out, err := w.run("check", "-root", w.root, "-key", textOf("registry"), "-previous", w.prev); err != nil || out != "ok\n" {
		t.Fatalf("%s%v", out, err)
	}
	empty := w.prev
	w.publish()
	if got := w.same(w.dist, empty); got != "changed" {
		t.Errorf("a new addon is %s", got)
	}

	// A new version goes to main, and the pull request of another author is cut from that commit.
	w.release(1, "acme/shop", "1.1.0", "")
	w.release(2, "other/tool", "1.0.0", "")
	if out, err := w.sync(); err != nil || w.main != "commit-on-base" || len(w.pulls) != 1 {
		t.Fatalf("a new version: main %q, %d pull requests, %v\n%s", w.main, len(w.pulls), err, out)
	}
	w.publish()

	// The author's repository is gone: the addon is published on, and every run moves the term.
	last := w.prev
	delete(w.repos, 1)
	delete(w.repos, 2)
	w.main, w.now = "", w.now.Add(8*time.Hour)
	if out, err := w.sync(); err != nil || w.main != "" || !strings.Contains(out, "skip acme/shop: the repository is gone") {
		t.Fatalf("%s%v", out, err)
	}
	w.publish()
	if got := w.same(w.dist, last); got != "same" {
		t.Errorf("a run without news is %s", got)
	}
	out, err := w.run("verify", "-key", textOf("registry"), w.dist)
	if err != nil || !strings.Contains(out, "ok: root 4 until 2027-03-12T20:00:00Z") || !strings.Contains(out, "ok: acme/shop 1.1.0") {
		t.Errorf("%s%v", out, err)
	}
	w.now = w.now.Add(8 * 24 * time.Hour)
	_, err = w.run("verify", "-key", textOf("registry"), w.dist)
	refused(t, "a root past its end", err, "it ended at")
}

// TestCrowd: the topic is anybody's to put on any number of repositories, and the token has a number of
// requests an hour. A run reads some of the new ones, and what the registry has goes on.
func TestCrowd(t *testing.T) {
	w := newWorld(t)
	w.release(1, "acme/shop", "1.0.0", "")
	if _, err := w.sync(); err != nil {
		t.Fatal(err)
	}
	w.put()
	w.release(1, "acme/shop", "1.1.0", "")
	const crowd = strangersMax + 5
	for id := int64(2); id < 2+crowd; id++ {
		w.release(id, fmt.Sprintf("mallory/a%d", id), "1.0.0", "")
	}
	out, err := w.sync()
	if err != nil || w.main == "" || len(w.pulls) != strangersMax {
		t.Fatalf("main %q, %d pull requests, %v", w.main, len(w.pulls), err)
	}
	if n := strings.Count(out, "not read in this run"); n != crowd-strangersMax {
		t.Errorf("%d repositories are told that they wait:\n%s", n, out)
	}
}

func TestDryRun(t *testing.T) {
	w := newWorld(t)
	w.release(1, "acme/shop", "1.0.0", "")
	w.write("v3/revoked.json", `{"keys": [], "refs": [], "versions": [], "min_safe": {}}`)
	out, err := w.sync("-dry-run")
	if err != nil || len(w.pulls) != 0 || w.tree != nil || !strings.Contains(out, "review community-v3/repo-1") {
		t.Errorf("%s%v", out, err)
	}
	if _, err := w.run("sync", "-root", w.root); err == nil {
		t.Error("a run without -base")
	}
}

// TestMainMoved: without the commit there are no pull requests, which would be cut from nothing.
func TestMainMoved(t *testing.T) {
	w := newWorld(t)
	w.release(1, "acme/shop", "1.0.0", "")
	if _, err := w.sync(); err != nil {
		t.Fatal(err)
	}
	w.put()
	w.release(1, "acme/shop", "1.1.0", "")
	w.release(2, "other/tool", "1.0.0", "")
	w.refuse = true
	_, err := w.sync()
	refused(t, "main has moved", err, "commit:")
	if len(w.pulls) != 0 {
		t.Errorf("%d pull requests", len(w.pulls))
	}
}

// TestSummary: a table for authors, in which a text of one of them breaks nothing.
func TestSummary(t *testing.T) {
	w := newWorld(t)
	w.release(1, "acme/shop", "1.0.0", "")
	w.releases["acme/shop"][trustdoc.ManifestFile] = []byte(`{"::error::x | [y](https://evil.example)": 1}`)
	out, err := w.sync()
	if err != nil {
		t.Fatal(err)
	}
	for line := range strings.Lines(out) {
		if strings.HasPrefix(line, "::") {
			t.Errorf("a command in the log: %s", line)
		}
	}
	body, err := os.ReadFile(w.summary)
	if err != nil {
		t.Fatal(err)
	}
	line := string(body)[strings.Index(string(body), "| `acme/shop`"):]
	if !strings.HasPrefix(line, "| `acme/shop` | **skipped**: `") || strings.Count(line, "|")-strings.Count(line, `\|`) != 3 || strings.Count(line, "`") != 4 {
		t.Errorf("the summary: %s", line)
	}
}

func TestBuildRefuses(t *testing.T) {
	released := func(t *testing.T) *world {
		w := newWorld(t)
		w.release(1, "acme/shop", "1.0.0", "")
		if _, err := w.sync(); err != nil {
			t.Fatal(err)
		}
		w.put()
		w.publish("-first")
		return w
	}
	// put is the checkout with what another run made of acme/shop, whoever put it there.
	put := func(owner int64, more string) func(*world) {
		return func(w *world) {
			other := newWorld(t)
			other.release(1, "acme/shop", "1.0.0", more)
			repo := other.repos[1]
			repo.Owner.ID = owner
			other.repos[1] = repo
			if _, err := other.sync(); err != nil {
				t.Fatal(err)
			}
			other.put()
			w.root = other.root
		}
	}
	for name, c := range map[string]struct {
		change func(*world)
		more   []string
		want   string
	}{
		"no last release":     {func(w *world) { w.prev = w.t.TempDir() }, nil, "takes -first"},
		"the first one twice": {func(*world) {}, []string{"-first"}, "is out already"},
		"half a last release": {func(w *world) {
			if err := os.Remove(filepath.Join(w.prev, trustdoc.RootFile+trustdoc.SigSuffix)); err != nil {
				w.t.Fatal(err)
			}
		}, nil, "without its signature"},
		"another key": {func(w *world) { w.env[keySecret] = pemOf(w.t, "mallory") }, nil, "is not the key of the registry"},
		"a last release of another key": {func(w *world) {
			body, err := os.ReadFile(filepath.Join(w.prev, trustdoc.RootFile))
			if err != nil {
				w.t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(w.prev, trustdoc.RootFile), append(body, ' '), 0o644); err != nil {
				w.t.Fatal(err)
			}
		}, nil, "signature"},
		"no key": {func(w *world) { w.env[keySecret] = "" }, nil, "it is not set"},
		"an addon taken": {func(w *world) {
			if err := os.RemoveAll(filepath.Join(w.root, "v3", "addons")); err != nil {
				w.t.Fatal(err)
			}
		}, nil, "is published and not in v3/addons/"},
		"other bytes of a version": {put(101, `"homepage": "https://acme.dev",`), nil, "version 1.0.0 of acme/shop is published with other bytes"},
		"a namespace handed on":    {put(202, ""), nil, "acme/shop is published for the account 101 of GitHub, not for 202"},
		"half of the last docs": {func(w *world) {
			if err := os.Remove(filepath.Join(w.prev, trustdoc.AddonFile("acme/shop"))); err != nil {
				w.t.Fatal(err)
			}
		}, nil, trustdoc.AddonFile("acme/shop")},
	} {
		w := released(t)
		c.change(w)
		refused(t, name, w.build(c.more...), c.want)
	}
}
