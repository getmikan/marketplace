package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/getmikan/marketplace/internal/catalog"
	"github.com/getmikan/marketplace/internal/community"
)

// fakeSource is GitHub as the sync sees it, with what the run asked it to do.
type fakeSource struct {
	repos     []community.Repo
	files     map[string][]byte // release file by repository
	prs       community.PullRequests
	commitErr error
	reviewErr error
	committed community.Change
	opened    []community.Review
	refreshed map[int]community.Review
}

func (f *fakeSource) Search(context.Context, string) ([]community.Repo, error) { return f.repos, nil }
func (f *fakeSource) RepoByID(_ context.Context, id int64) (*community.Repo, error) {
	for _, r := range f.repos {
		if r.ID == id {
			return &r, nil
		}
	}
	return nil, nil
}
func (f *fakeSource) Release(_ context.Context, fullName string) ([]byte, []byte, error) {
	if file, ok := f.files[fullName]; ok {
		return file, nil, nil
	}
	return nil, nil, community.ErrNoRelease
}
func (f *fakeSource) Downloads(context.Context, string, string) (int, error) {
	return 0, community.ErrNoCount
}
func (f *fakeSource) PullRequests(context.Context) (community.PullRequests, error) { return f.prs, nil }
func (f *fakeSource) CommitMain(_ context.Context, _, _ string, files community.Change) (string, error) {
	if f.commitErr != nil {
		return "", f.commitErr
	}
	f.committed = files
	return "abc", nil
}
func (f *fakeSource) OpenReview(_ context.Context, _ string, r community.Review) error {
	if f.reviewErr != nil {
		return f.reviewErr
	}
	f.opened = append(f.opened, r)
	return nil
}
func (f *fakeSource) RefreshReview(_ context.Context, _ string, number int, r community.Review) (bool, error) {
	if f.reviewErr != nil {
		return false, f.reviewErr
	}
	f.refreshed[number] = r
	return true, nil
}

func release(t *testing.T, id, digestChar string) []byte {
	t.Helper()
	data, err := json.Marshal(map[string]any{"id": id, "name": map[string]string{"en": "Hello"}, "version": "1.0.0", "protocol": 2,
		"kind": "generic", "mode": "client", "permissions": []string{"kv"}, "image": "ghcr.io/author/" + id,
		"digest": "sha256:" + strings.Repeat(digestChar, 64)})
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// registry is a checkout with one listed addon, "known" of Known/known (repository 1), at the
// build "a".
func registry(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	doc, err := community.ParseDoc(release(t, "known", "a"), nil, "")
	if err != nil {
		t.Fatal(err)
	}
	a := community.Addon{Entry: doc.Entries[0], Repo: "github.com/Known/known", RepoID: 1, AddedAt: 100, UpdatedAt: 100}
	if err := os.MkdirAll(filepath.Join(root, "addons", "known"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, a.Path()), community.Encode(a), 0o644); err != nil {
		t.Fatal(err)
	}
	return root
}

func fakeRun(t *testing.T) *fakeSource {
	listed := func(id int64, name string) community.Repo {
		return community.Repo{ID: id, FullName: name, Topics: []string{community.Topic}}
	}
	return &fakeSource{
		repos: []community.Repo{listed(1, "Known/known"), listed(2, "New/new"), listed(3, "Waits/waits"), listed(4, "Bare/bare")},
		files: map[string][]byte{
			"Known/known": release(t, "known", "b"), // a new build: goes in by itself
			"New/new":     release(t, "new", "c"),   // a new repository: a pull request
			"Waits/waits": release(t, "waits", "d"), // a pull request open: brought up to date
		},
		prs:       community.PullRequests{Open: map[string]int{community.Branch(3): 5}},
		refreshed: map[int]community.Review{},
	}
}

func TestSyncRun(t *testing.T) {
	src := fakeRun(t)
	var out, sum bytes.Buffer
	if err := sync(context.Background(), src, registry(t), "base", nil, false, 900, &out, &sum); err != nil {
		t.Fatal(err)
	}
	if len(src.committed) != 1 || len(src.opened) != 1 || src.opened[0].Branch != community.Branch(2) || src.refreshed[5].Branch != community.Branch(3) {
		t.Fatalf("commit %v, opened %+v, refreshed %+v", src.committed, src.opened, src.refreshed)
	}
	log := out.String()
	for _, want := range []string{"skip Bare/bare: " + community.ErrNoRelease.Error(), "Known/known: update known 1.0.0 → 1.0.0", "refreshed #5"} {
		if !strings.Contains(log, want) {
			t.Errorf("log lacks %q:\n%s", want, log)
		}
	}
	summary := sum.String()
	for _, want := range []string{"| [Bare/bare](https://github.com/Bare/bare) | **skipped**: ", "| [New/new](https://github.com/New/new) | pull request: a repository new to the registry |", "#5 waits for a maintainer"} {
		if !strings.Contains(summary, want) {
			t.Errorf("summary lacks %q:\n%s", want, summary)
		}
	}
}

// A pull request that could not be opened or brought up to date does not fail the run: what
// went to main is published all the same, and the next run tries again. A commit that failed
// does fail it.
func TestSyncReviewFailure(t *testing.T) {
	src := fakeRun(t)
	src.reviewErr = errors.New("github: HTTP 502")
	var out, sum bytes.Buffer
	if err := sync(context.Background(), src, registry(t), "base", nil, false, 900, &out, &sum); err != nil {
		t.Fatalf("a failed pull request fails the run: %v", err)
	}
	if len(src.committed) != 1 || !strings.Contains(out.String(), "::warning title=community sync::review community/repo-2: github: HTTP 502") ||
		!strings.Contains(sum.String(), "Failed, tried again by the next run") {
		t.Fatalf("told:\n%s\n%s", out.String(), sum.String())
	}
	src = fakeRun(t)
	src.commitErr = errors.New("github: HTTP 422")
	if err := sync(context.Background(), src, registry(t), "base", nil, false, 900, &out, nil); err == nil {
		t.Fatal("a failed commit fails the run")
	}
}

func TestSyncDryRun(t *testing.T) {
	src := fakeRun(t)
	var out, sum bytes.Buffer
	if err := sync(context.Background(), src, registry(t), "", nil, true, 900, &out, &sum); err != nil {
		t.Fatal(err)
	}
	if src.committed != nil || len(src.opened) != 0 || len(src.refreshed) != 0 {
		t.Fatal("a dry run changes nothing")
	}
	if !strings.Contains(sum.String(), "(dry run: nothing was changed)") || !strings.Contains(out.String(), "commit addons/known/known.json") {
		t.Fatalf("dry run:\n%s\n%s", out.String(), sum.String())
	}
}

func TestCell(t *testing.T) {
	if got := cell("a|b\n<img src=x> & `c`"); got != `a\|b &lt;img src=x&gt; &amp; `+"`c`" {
		t.Fatalf("cell: %q", got)
	}
	if got := escapeCommand("50% done\nnext"); got != "50%25 done%0Anext" {
		t.Fatalf("command: %q", got)
	}
}

// The official catalog's ids come only from a catalog under its own signature, index.json.sig2
// by the catalog's key: index.json.sig, the release key's signature for the panels before
// 0.5.2.0, is not looked at, and a .sig2 by another key is refused.
func TestOfficialIDsNeedTheCatalogsSignature(t *testing.T) {
	_, other, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "index.json")
	data := []byte(`{"version":1,"updated":"2026-12-13T00:00:00Z","adapters":[]}`)
	write := func(name string, content []byte) {
		t.Helper()
		if err := os.WriteFile(name, content, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(file, data)
	write(file+".sig", []byte(base64.StdEncoding.EncodeToString(ed25519.Sign(other, data))+"\n"))
	if _, err := officialIDs(context.Background(), file); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a catalog with index.json.sig alone: %v, want index.json.sig2 missing", err)
	}
	write(file+catalog.SigSuffix, []byte(catalog.SignIn(catalog.Context, data, other)+"\n"))
	if _, err := officialIDs(context.Background(), file); !errors.Is(err, catalog.ErrSignature) {
		t.Fatalf("index.json.sig2 by another key: %v", err)
	}
}

// verify, which the registry's sync.yml runs on what it publishes, checks index.json.sig2
// alone: an index.json.sig beside it is not looked at, and without the .sig2 the index does
// not verify.
func TestVerifyReadsOnlySig2(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	idx, err := community.Build(nil, nil, nil, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.MarshalIndent(idx, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "index.json")
	for name, content := range map[string]string{
		file:                     string(data),
		file + catalog.SigSuffix: community.SignIn(data, priv) + "\n",
		file + ".sig":            "not a signature\n",
	} {
		if err := os.WriteFile(name, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	args := []string{"verify", "-key", base64.StdEncoding.EncodeToString(pub), file}
	var out bytes.Buffer
	if err := run(context.Background(), args, &out); err != nil {
		t.Fatalf("index.json.sig2 with an index.json.sig beside it: %v", err)
	}
	if err := os.Remove(file + catalog.SigSuffix); err != nil {
		t.Fatal(err)
	}
	if err := run(context.Background(), args, &out); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("index.json.sig alone: %v, want index.json.sig2 missing", err)
	}
}
