package github

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeGitHub answers what the indexer asks of the API and keeps what it was asked to do.
type fakeGitHub struct {
	mu    sync.Mutex
	tries map[string]int
	trees []map[string]any
	refs  map[string]string
	posts []map[string]any  // the pull requests opened
	edits []map[string]any  // the pull requests written again
	files map[string]string // of the branch community-v3/repo-9
	// answers are the answers by path, for what is only read.
	answers map[string]func(w http.ResponseWriter, try int)
}

func (f *fakeGitHub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	path := r.URL.Path
	f.tries[path]++
	if r.Header.Get("Authorization") != "Bearer tok" {
		http.Error(w, "no token", http.StatusUnauthorized)
		return
	}
	if answer := f.answers[path+"?"+r.URL.Query().Get("state")]; answer != nil {
		answer(w, f.tries[path])
		return
	}
	var in map[string]any
	_ = json.NewDecoder(r.Body).Decode(&in)
	path, ours := strings.CutPrefix(path, "/repos/getmikan/reg/")
	if !ours {
		http.NotFound(w, r)
		return
	}
	f.registry(w, r.Method+" "+path, r.URL.Query().Get("ref"), in)
}

func (f *fakeGitHub) registry(w http.ResponseWriter, call, ref string, in map[string]any) {
	name, isBranch := strings.CutPrefix(call, "PATCH git/refs/heads/")
	file, isFile := strings.CutPrefix(call, "GET contents/")
	switch {
	case isFile:
		content, ok := f.files[file]
		if ref != "community-v3/repo-9" || !ok {
			http.Error(w, "none", http.StatusNotFound)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"encoding": "base64", "content": []byte(content)})
	case strings.HasPrefix(call, "GET git/commits/"):
		_, _ = io.WriteString(w, `{"tree": {"sha": "tree0"}}`)
	case call == "POST git/trees":
		f.trees = append(f.trees, in)
		_, _ = io.WriteString(w, `{"sha": "tree1"}`)
	case call == "POST git/commits":
		_, _ = io.WriteString(w, `{"sha": "commit1"}`)
	case call == "POST git/refs":
		name := strings.TrimPrefix(in["ref"].(string), "refs/heads/")
		if _, there := f.refs[name]; there {
			http.Error(w, "Reference already exists", http.StatusUnprocessableEntity)
			return
		}
		f.refs[name] = in["sha"].(string)
	case isBranch && (name != "main" || in["force"] == false):
		f.refs[name] = in["sha"].(string)
	case call == "POST pulls":
		f.posts = append(f.posts, in)
	case strings.HasPrefix(call, "PATCH pulls/"):
		f.edits = append(f.edits, in)
	default:
		http.Error(w, call, http.StatusBadRequest)
	}
}

func text(body string) func(http.ResponseWriter, int) {
	return func(w http.ResponseWriter, _ int) { _, _ = io.WriteString(w, body) }
}

func testClient(t *testing.T, answers map[string]func(http.ResponseWriter, int)) (*Client, *fakeGitHub) {
	t.Helper()
	f := &fakeGitHub{tries: map[string]int{}, refs: map[string]string{"community-v3/repo-7": "old"}, files: map[string]string{}, answers: answers}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	c := New("tok", "getmikan/reg")
	c.API, c.Waits = srv.URL, []time.Duration{0, 0}
	return c, f
}

// TestRetries: a failure that passes is tried again, and a rate limit is no answer about a repository.
func TestRetries(t *testing.T) {
	fail := func(status int, header, value, body string) func(http.ResponseWriter, int) {
		return func(w http.ResponseWriter, _ int) {
			if header != "" {
				w.Header().Set(header, value)
			}
			http.Error(w, body, status)
		}
	}
	after := func(n int, failed func(http.ResponseWriter, int)) func(http.ResponseWriter, int) {
		return func(w http.ResponseWriter, try int) {
			if try <= n {
				failed(w, try)
				return
			}
			_, _ = io.WriteString(w, `{"id": 5, "full_name": "Acme/shop", "owner": {"id": 100, "login": "Acme"}}`)
		}
	}
	for name, c := range map[string]struct {
		answer func(http.ResponseWriter, int)
		tries  int
		repo   bool
		failed bool
	}{
		"two 502":              {after(2, fail(502, "", "", "bad gateway")), 3, true, false},
		"down":                 {fail(503, "", "", "down"), 3, false, true},
		"a short Retry-After":  {after(1, fail(403, "Retry-After", "0", "slow down")), 2, true, false},
		"a long Retry-After":   {fail(403, "Retry-After", "3600", "slow down"), 1, false, true},
		"an endless one":       {fail(429, "Retry-After", "9223372036854775807", "slow down"), 1, false, true},
		"a limit in the text":  {fail(403, "", "", "You have exceeded a secondary rate limit."), 1, false, true},
		"the repository moved": {after(0, nil), 1, true, false},
		"deleted":              {fail(404, "", "", "Not Found"), 1, false, false},
		"blocked":              {fail(451, "", "", "DMCA"), 1, false, false},
		"no access":            {fail(403, "", "", "Repository access blocked"), 1, false, false},
	} {
		client, f := testClient(t, map[string]func(http.ResponseWriter, int){"/repositories/5?": c.answer})
		repo, err := client.RepoByID(t.Context(), 5)
		if (repo != nil) != c.repo || (err != nil) != c.failed || f.tries["/repositories/5"] != c.tries {
			t.Errorf("%s: %+v, %v after %d tries", name, repo, err, f.tries["/repositories/5"])
		}
		if repo != nil && (repo.Owner.ID != 100 || repo.Owner.Login != "Acme") {
			t.Errorf("%s: owner %+v", name, repo.Owner)
		}
	}
}

func TestRelease(t *testing.T) {
	const assets = "/repos/Acme/shop/releases/assets/"
	latest := `{"published_at": "2027-03-05T09:30:00Z", "assets": [{"id": 1, "name": "mikan.addon.json"}, {"id": 2, "name": "big.sig"}, {"id": 3, "name": "other.zip"}]}`
	client, f := testClient(t, map[string]func(http.ResponseWriter, int){
		"/repos/Acme/shop/releases/latest?": text(latest),
		assets + "1?":                       text("0123456789"),
		assets + "2?":                       text(strings.Repeat("x", 11)),
		"/repos/Acme/huge/releases/latest?": text(`{"x": "` + strings.Repeat("x", answerMax) + `"}`),
	})
	rel, err := client.Release(t.Context(), "Acme/shop", map[string]int64{"mikan.addon.json": 10, "absent.json": 10})
	if err != nil || len(rel.Files) != 1 || string(rel.Files["mikan.addon.json"]) != "0123456789" || rel.PublishedAt.Hour() != 9 {
		t.Errorf("%+v, %v", rel, err)
	}
	if f.tries[assets+"3"] != 0 {
		t.Error("a file nobody asked for was read")
	}
	if _, err := client.Release(t.Context(), "Acme/shop", map[string]int64{"big.sig": 10}); !errors.Is(err, ErrTooLarge) {
		t.Errorf("a file over its limit: %v", err)
	}
	if _, err := client.Release(t.Context(), "Acme/huge", nil); !errors.Is(err, ErrTooLarge) {
		t.Errorf("an answer over the limit: %v", err)
	}
	if _, err := client.Release(t.Context(), "Acme/none", nil); !errors.Is(err, ErrNoRelease) {
		t.Errorf("no release: %v", err)
	}
}

func TestSearch(t *testing.T) {
	page := make([]Repo, 100)
	for i := range page {
		page[i].ID = int64(i + 1)
	}
	full, err := json.Marshal(map[string]any{"items": page})
	if err != nil {
		t.Fatal(err)
	}
	client, f := testClient(t, map[string]func(http.ResponseWriter, int){"/search/repositories?": func(w http.ResponseWriter, try int) {
		if try == 1 {
			_, _ = w.Write(full)
			return
		}
		_, _ = io.WriteString(w, `{"items": [{"id": 101}]}`)
	}})
	repos, err := client.Search(t.Context(), "mikan-addon")
	if err != nil || len(repos) != 101 || f.tries["/search/repositories"] != 2 {
		t.Errorf("%d repositories, %v after %d pages", len(repos), err, f.tries["/search/repositories"])
	}
}

func head(branch, repo string, number int, more string) string {
	return `{"number": ` + strconv.Itoa(number) + `, "head": {"ref": "` + branch + `", "repo": ` + repo + `}` + more + `}`
}

// TestPullRequests: only those of the registry's own branches count, and the newest of a branch.
func TestPullRequests(t *testing.T) {
	const own, fork = `{"full_name": "getmikan/reg"}`, `{"full_name": "mallory/reg"}`
	const rejected = `, "labels": [{"name": "Rejected"}]`
	client, _ := testClient(t, map[string]func(http.ResponseWriter, int){
		"/repos/getmikan/reg/pulls?open": text("[" + strings.Join([]string{head("r-1", own, 9, ""), head("r-2", fork, 10, ""), head("r-3", "null", 11, "")}, ",") + "]"),
		"/repos/getmikan/reg/pulls?closed": text("[" + strings.Join([]string{
			head("r-4", own, 8, rejected), head("r-4", own, 7, ""),
			head("r-5", own, 6, rejected+`, "merged_at": "2027-03-01T00:00:00Z"`), head("r-5", own, 5, rejected),
			head("r-6", own, 4, ""), head("r-7", fork, 3, rejected)}, ",") + "]"),
	})
	prs, err := client.PullRequests(t.Context())
	if err != nil || len(prs.Open) != 1 || prs.Open["r-1"] != 9 || len(prs.Rejected) != 1 || prs.Rejected["r-4"] != 8 {
		t.Errorf("%+v, %v", prs, err)
	}
}

func TestCommitMain(t *testing.T) {
	client, f := testClient(t, nil)
	sha, err := client.CommitMain(t.Context(), "base0", "chore: sync", Change{"v3/b.json": []byte("<{}>\n"), "v3/a.json": nil})
	if err != nil || sha != "commit1" || f.refs["main"] != "commit1" {
		t.Fatalf("%s, %v, %v", sha, err, f.refs)
	}
	tree := f.trees[0]["tree"].([]any)
	gone, put := tree[0].(map[string]any), tree[1].(map[string]any)
	if null, named := gone["sha"]; !named || null != nil || gone["content"] != nil {
		t.Errorf("a deletion is a null sha: %v", gone)
	}
	if _, named := put["sha"]; named || put["content"] != "<{}>\n" {
		t.Errorf("a file is its content: %v", put)
	}
	if _, err := client.CommitMain(t.Context(), "base0", "x", Change{"v3/a.json": {0xff}}); err == nil {
		t.Error("bytes JSON would change are taken")
	}
}

func TestReviews(t *testing.T) {
	client, f := testClient(t, nil)
	r := Review{Branch: "community-v3/repo-7", Title: "t", Body: "b", Files: Change{"v3/a.json": []byte("{}")}}
	if err := client.OpenReview(t.Context(), "base0", r); err != nil {
		t.Fatal(err)
	}
	if f.refs[r.Branch] != "commit1" || len(f.posts) != 1 || f.posts[0]["head"] != r.Branch || f.posts[0]["base"] != "main" {
		t.Errorf("a branch left from a closed one: %v %v", f.refs, f.posts)
	}

	f.files["v3/a.json"] = "{}"
	r = Review{Branch: "community-v3/repo-9", PR: 9, Title: "t", Body: "new", Files: Change{"v3/a.json": []byte("{}"), "v3/gone.json": nil}}
	if changed, err := client.RefreshReview(t.Context(), "base0", r); err != nil || changed || len(f.edits) != 0 {
		t.Errorf("the same files: %v, %v", changed, err)
	}
	for name, files := range map[string]Change{
		"other bytes": {"v3/a.json": []byte("{ }")},
		"a new file":  {"v3/a.json": []byte("{}"), "v3/b.json": []byte("{}")},
		"a deletion":  {"v3/a.json": nil},
	} {
		f.edits, r.Files = nil, files
		if changed, err := client.RefreshReview(t.Context(), "base0", r); err != nil || !changed || len(f.edits) != 1 || f.refs[r.Branch] != "commit1" {
			t.Errorf("%s: %v, %v", name, changed, err)
		}
	}
}
