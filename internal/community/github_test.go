package community

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeGitHub answers what the indexer asks of the API and keeps what it was asked to do.
type fakeGitHub struct {
	mu      sync.Mutex
	calls   []string
	trees   []map[string]any
	refs    map[string]string
	prs     []map[string]any
	edits   map[string]map[string]any // PATCH of a pull request, by path
	files   map[string]string         // contents of community/repo-9, by path
	prExist bool                      // POST pulls answers that one already exists
}

func (f *fakeGitHub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, r.Method+" "+r.URL.Path)
	if r.Header.Get("Authorization") != "Bearer tok" {
		http.Error(w, "no token", http.StatusUnauthorized)
		return
	}
	var in map[string]any
	if r.Body != nil {
		data, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(data, &in)
	}
	reply := func(v any) { _ = json.NewEncoder(w).Encode(v) }
	switch p := r.URL.Path; {
	case p == "/search/repositories":
		if !strings.Contains(r.URL.Query().Get("q"), "topic:mikan-addon") {
			http.Error(w, "q", http.StatusBadRequest)
			return
		}
		reply(map[string]any{"items": []any{map[string]any{"id": 7, "full_name": "Author/hello", "topics": []string{"mikan-addon"}, "stargazers_count": 2}}})
	case p == "/repositories/7":
		reply(map[string]any{"id": 7, "full_name": "Author/hello", "owner": map[string]any{"id": 42, "login": "Author"}})
	case p == "/repositories/8":
		http.NotFound(w, r)
	case p == "/repos/Author/hello/releases/latest":
		reply(map[string]any{"assets": []any{map[string]any{"id": 1, "name": "mikan-addon.json", "size": 10}, map[string]any{"id": 2, "name": "other.zip"}}})
	case p == "/repos/Author/hello/releases/assets/1":
		if r.Header.Get("Accept") != "application/octet-stream" {
			http.Error(w, "accept", http.StatusBadRequest)
			return
		}
		_, _ = w.Write([]byte(`{"id":"hello"}`))
	case p == "/repos/None/x/releases/latest":
		http.NotFound(w, r)
	case p == "/repos/getmikan/reg/pulls" && r.Method == http.MethodGet:
		label := func(n string) []any { return []any{map[string]any{"name": n}} }
		if r.URL.Query().Get("state") == "open" {
			reply([]any{map[string]any{"number": 9, "head": map[string]any{"ref": "community/repo-9"}}})
			return
		}
		// Closed, newest first: repo-5 turned down (twice: the newest counts), repo-6 merged
		// with the label left on, repo-7 closed without it.
		reply([]any{
			map[string]any{"number": 8, "head": map[string]any{"ref": "community/repo-5"}, "labels": label("Rejected")},
			map[string]any{"number": 6, "head": map[string]any{"ref": "community/repo-6"}, "merged_at": "2026-12-01T00:00:00Z", "labels": label("rejected")},
			map[string]any{"number": 4, "head": map[string]any{"ref": "community/repo-7"}, "labels": label("bug")},
			map[string]any{"number": 2, "head": map[string]any{"ref": "community/repo-5"}, "labels": label("rejected")},
		})
	case strings.HasPrefix(p, "/repos/getmikan/reg/contents/"):
		if r.URL.Query().Get("ref") != "community/repo-9" {
			http.Error(w, "ref", http.StatusBadRequest)
			return
		}
		content, ok := f.files[strings.TrimPrefix(p, "/repos/getmikan/reg/contents/")]
		if !ok {
			http.NotFound(w, r)
			return
		}
		// GitHub breaks the base64 in lines.
		enc := base64.StdEncoding.EncodeToString([]byte(content))
		reply(map[string]any{"encoding": "base64", "content": enc[:len(enc)/2] + "\n" + enc[len(enc)/2:]})
	case strings.HasPrefix(p, "/repos/getmikan/reg/pulls/") && r.Method == http.MethodPatch:
		f.edits[p] = in
	case strings.HasPrefix(p, "/repos/getmikan/reg/git/commits/"):
		reply(map[string]any{"tree": map[string]any{"sha": "tree0"}})
	case p == "/repos/getmikan/reg/git/trees":
		f.trees = append(f.trees, in)
		reply(map[string]any{"sha": "tree1"})
	case p == "/repos/getmikan/reg/git/commits":
		reply(map[string]any{"sha": "commit1"})
	case p == "/repos/getmikan/reg/git/refs":
		ref := in["ref"].(string)
		if _, ok := f.refs[ref]; ok {
			http.Error(w, "exists", http.StatusUnprocessableEntity)
			return
		}
		f.refs[ref] = in["sha"].(string)
	case strings.HasPrefix(p, "/repos/getmikan/reg/git/refs/heads/"):
		ref := "refs/heads/" + strings.TrimPrefix(p, "/repos/getmikan/reg/git/refs/heads/")
		if ref == "refs/heads/main" && in["force"] == true {
			http.Error(w, "main is never forced", http.StatusBadRequest)
			return
		}
		f.refs[ref] = in["sha"].(string)
	case p == "/repos/getmikan/reg/pulls" && r.Method == http.MethodPost:
		if f.prExist {
			http.Error(w, `{"message":"Validation Failed","errors":[{"message":"A pull request already exists for getmikan:community/repo-7."}]}`, http.StatusUnprocessableEntity)
			return
		}
		f.prs = append(f.prs, in)
	default:
		http.NotFound(w, r)
	}
}

func testGitHub(t *testing.T) (*GitHub, *fakeGitHub) {
	f := &fakeGitHub{refs: map[string]string{"refs/heads/community/repo-7": "old"}, edits: map[string]map[string]any{}, files: map[string]string{}}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	g := NewGitHub("tok", "getmikan/reg")
	g.API = srv.URL
	g.Waits = []time.Duration{0, 0}
	return g, f
}

func TestGitHubReads(t *testing.T) {
	g, _ := testGitHub(t)
	ctx := context.Background()
	repos, err := g.Search(ctx, Topic)
	if err != nil || len(repos) != 1 || repos[0].FullName != "Author/hello" || repos[0].Stars != 2 {
		t.Fatalf("search: %v %+v", err, repos)
	}
	if r, err := g.RepoByID(ctx, 7); err != nil || r == nil || r.Owner.ID != 42 {
		t.Fatalf("the owner's id: %+v, %v", r, err)
	}
	if r, err := g.RepoByID(ctx, 8); err != nil || r != nil {
		t.Fatalf("a repository gone: %v %+v", err, r)
	}
	file, sig, err := g.Release(ctx, "Author/hello")
	if err != nil || string(file) != `{"id":"hello"}` || sig != nil {
		t.Fatalf("release: %v %q %q", err, file, sig)
	}
	if _, _, err := g.Release(ctx, "None/x"); !errors.Is(err, ErrNoRelease) {
		t.Fatalf("no release: %v", err)
	}
	prs, err := g.PullRequests(ctx)
	if err != nil || len(prs.Open) != 1 || prs.Open["community/repo-9"] != 9 {
		t.Fatalf("open: %v %+v", err, prs)
	}
	// Turned down: closed unmerged with the label, any case; a merged one or one closed without
	// the label is not.
	if len(prs.Rejected) != 1 || prs.Rejected["community/repo-5"] != 8 {
		t.Fatalf("rejected: %+v", prs.Rejected)
	}
}

func TestGitHubWrites(t *testing.T) {
	g, f := testGitHub(t)
	ctx := context.Background()
	sha, err := g.CommitMain(ctx, "base0", "chore: sync", Change{"addons/a/x.json": []byte("{}\n"), "addons/a/y.json": nil})
	if err != nil || sha != "commit1" || f.refs["refs/heads/main"] != "commit1" {
		t.Fatalf("commit: %v %v", err, f.refs)
	}
	tree := f.trees[0]["tree"].([]any)
	if f.trees[0]["base_tree"] != "tree0" || len(tree) != 2 {
		t.Fatalf("tree %+v", f.trees[0])
	}
	if del := tree[1].(map[string]any); del["path"] != "addons/a/y.json" || del["sha"] != nil || del["content"] != nil {
		t.Fatalf("a deletion is a null sha: %+v", del)
	}
	if _, hasSHA := tree[0].(map[string]any)["sha"]; hasSHA {
		t.Fatalf("a file carries its content and no sha: %+v", tree[0])
	}
	if _, isNull := tree[1].(map[string]any)["sha"]; !isNull {
		t.Fatal("a deletion names its sha as null")
	}
	// A branch left from a closed pull request is reset.
	if err := g.OpenReview(ctx, "base0", Review{Branch: "community/repo-7", Title: "community: add", Body: "b", Files: Change{"addons/a/x.json": []byte("{}")}}); err != nil {
		t.Fatal(err)
	}
	if f.refs["refs/heads/community/repo-7"] != "commit1" || len(f.prs) != 1 || f.prs[0]["head"] != "community/repo-7" || f.prs[0]["base"] != "main" {
		t.Fatalf("review: %v %+v", f.refs, f.prs)
	}
	// A pull request that already exists (a try before went through): the review is open.
	f.prExist = true
	if err := g.OpenReview(ctx, "base0", Review{Branch: "community/repo-7", Title: "t", Body: "b", Files: Change{"addons/a/x.json": []byte("{}")}}); err != nil {
		t.Fatalf("already exists: %v", err)
	}
}

// An open pull request is cut again only when the author's release changed what a reviewer
// looks at: not for a star, a count or the time.
func TestGitHubRefreshReview(t *testing.T) {
	g, f := testGitHub(t)
	ctx := context.Background()
	a := addon("hello", "github.com/Author/hello", 9, "a")
	a.AddedAt, a.UpdatedAt = 100, 100
	f.files["addons/author/hello.json"] = string(Encode(a))
	later := a
	later.Stars, later.Downloads, later.AddedAt, later.UpdatedAt = 5, 1200, 900, 900
	r := Review{Branch: "community/repo-9", Title: "community: add Author/hello", Body: "new body", Files: Change{"addons/author/hello.json": Encode(later)}}
	if changed, err := g.RefreshReview(ctx, "base0", 9, r); err != nil || changed || len(f.edits) != 0 {
		t.Fatalf("the same build: %v %v %+v", changed, err, f.edits)
	}
	next := later
	next.Digest, next.Version = digest("b"), "1.1.0"
	r.Files["addons/author/hello.json"] = Encode(next)
	changed, err := g.RefreshReview(ctx, "base0", 9, r)
	if err != nil || !changed || f.refs["refs/heads/community/repo-9"] != "commit1" || f.edits["/repos/getmikan/reg/pulls/9"]["body"] != "new body" {
		t.Fatalf("a new build: %v %v %v %+v", changed, err, f.refs, f.edits)
	}
	// A file the review deletes that the branch still has, or one it adds that the branch
	// lacks, is a change too.
	for name, files := range map[string]Change{
		"deletion": {"addons/author/hello.json": nil},
		"addition": {"addons/author/other.json": Encode(next)},
	} {
		f.edits = map[string]map[string]any{}
		if changed, err := g.RefreshReview(ctx, "base0", 9, Review{Branch: "community/repo-9", Files: files}); err != nil || !changed {
			t.Fatalf("%s: %v %v", name, changed, err)
		}
	}
}

// A failure that passes is tried again; a rate limit is never an answer about the repository
// (a 403 of one must not take its addons out); a 403 of a repository blocked still is.
func TestGitHubRetries(t *testing.T) {
	var mu sync.Mutex
	tries := map[string]int{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		tries[r.URL.Path]++
		n := tries[r.URL.Path]
		mu.Unlock()
		switch r.URL.Path {
		case "/repositories/1": // two 502s, then the answer
			if n <= 2 {
				http.Error(w, "bad gateway", http.StatusBadGateway)
				return
			}
			_, _ = io.WriteString(w, `{"id":1,"full_name":"A/a"}`)
		case "/repositories/2": // a primary rate limit that resets in an hour
			w.Header().Set("X-RateLimit-Remaining", "0")
			w.Header().Set("X-RateLimit-Reset", fmt.Sprint(time.Now().Add(time.Hour).Unix()))
			http.Error(w, `{"message":"API rate limit exceeded"}`, http.StatusForbidden)
		case "/repositories/3": // a secondary rate limit, said only in the text
			http.Error(w, `{"message":"You have exceeded a secondary rate limit."}`, http.StatusForbidden)
		case "/repositories/4": // a repository blocked
			http.Error(w, `{"message":"Repository access blocked"}`, http.StatusForbidden)
		case "/repositories/5": // a rate limit that names a short wait, then the answer
			if n == 1 {
				w.Header().Set("Retry-After", "0")
				http.Error(w, "slow down", http.StatusTooManyRequests)
				return
			}
			_, _ = io.WriteString(w, `{"id":5,"full_name":"E/e"}`)
		case "/repositories/6": // down for good
			http.Error(w, "down", http.StatusServiceUnavailable)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	g := NewGitHub("tok", "getmikan/reg")
	g.API = srv.URL
	g.Waits = []time.Duration{0, 0}
	ctx := context.Background()
	if r, err := g.RepoByID(ctx, 1); err != nil || r == nil || r.FullName != "A/a" || tries["/repositories/1"] != 3 {
		t.Fatalf("502 twice: %v %+v %d", err, r, tries["/repositories/1"])
	}
	for _, id := range []int64{2, 3} {
		if r, err := g.RepoByID(ctx, id); err == nil || r != nil {
			t.Fatalf("rate limit %d: %v %+v", id, err, r)
		}
	}
	if tries["/repositories/2"] != 1 {
		t.Fatalf("a wait of an hour is not waited for: %d tries", tries["/repositories/2"])
	}
	if r, err := g.RepoByID(ctx, 4); err != nil || r != nil {
		t.Fatalf("blocked: %v %+v", err, r)
	}
	if r, err := g.RepoByID(ctx, 5); err != nil || r == nil {
		t.Fatalf("429 with Retry-After: %v %+v", err, r)
	}
	if _, err := g.RepoByID(ctx, 6); err == nil || tries["/repositories/6"] != 3 {
		t.Fatalf("down: %v after %d tries", err, tries["/repositories/6"])
	}
}

// The count of pulls comes off the package's page under the repository: the exact number of
// its title, for a ghcr.io image of the repository's owner only.
func TestGitHubDownloads(t *testing.T) {
	web := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/Author/hello/pkgs/container/hello":
			_, _ = io.WriteString(w, `<div><span class="d-block color-fg-muted">Total downloads</span>
<h3 title="12757">12.8K</h3></div>`)
		case "/Author/hello/pkgs/container/blank":
			_, _ = io.WriteString(w, `<html>no counts here</html>`)
		case "/Author/hello/pkgs/container/broken":
			http.Error(w, "down", http.StatusNotImplemented)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(web.Close)
	g := NewGitHub("tok", "getmikan/reg")
	g.Web = web.URL
	g.Waits = nil
	ctx := context.Background()
	for image, want := range map[string]int{
		"ghcr.io/author/hello":   12757, // owners are told apart without case, as GitHub does
		"ghcr.io/author/missing": 0,
		"ghcr.io/other/hello":    0, // a package of someone else's is no count of this addon
		"docker.io/author/hello": 0,
	} {
		if n, err := g.Downloads(ctx, "Author/hello", image); err != nil || n != want {
			t.Errorf("%s: %d %v, want %d", image, n, err, want)
		}
	}
	if _, err := g.Downloads(ctx, "Author/hello", "ghcr.io/author/broken"); err == nil {
		t.Error("a page that fails is an error: the count stays as it was")
	}
	// A page with no count on it is most likely a page GitHub changed: no count, rather than 0
	// for every addon at once.
	if _, err := g.Downloads(ctx, "Author/hello", "ghcr.io/author/blank"); !errors.Is(err, ErrNoCount) {
		t.Errorf("a page without a count: %v", err)
	}
}
