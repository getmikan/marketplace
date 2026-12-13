package community

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// FileLimit bounds an author's release file; SigLimit its signature.
const (
	FileLimit = 1 << 20
	SigLimit  = 4096
)

// ErrNoRelease: the repository has no release, or none with a mikan addon file.
var ErrNoRelease = errors.New("community: no release with mikan-addon.json or index.json")

// ErrNoCount: the package's page is there but shows no count of downloads, most likely because
// GitHub changed the page. The snapshot keeps the count it had rather than fall to 0.
var ErrNoCount = errors.New("community: the package's page shows no count of downloads")

// RejectedLabel is the label a maintainer puts on a pull request of the indexer's when closing
// it unmerged: the repository is turned down, and no pull request is opened for it again while
// the label stays. Taking the label off, or reopening the pull request, gives it another look.
// A pull request closed without the label is opened again by the next run.
const RejectedLabel = "rejected"

// MaxWait is the longest a request waits for GitHub to take it again: a rate limit that asks
// for longer fails the request.
const MaxWait = time.Minute

// GitHub is the REST API the indexer needs, with the workflow's token. API is the base
// (https://api.github.com; tests point it at a server of their own), Registry the registry's
// repository, owner/name. Web is the site (https://github.com): the count of pulls of a
// package is on its page, the API has none. Waits are the pauses before each new try of a
// request that failed in a way that passes (the network, a 5xx, a rate limit that names a wait
// of at most MaxWait): one failed answer does not end a run that comes again only hours later.
type GitHub struct {
	API      string
	Web      string
	Token    string
	Registry string
	Client   *http.Client
	Waits    []time.Duration
}

func NewGitHub(token, registry string) *GitHub {
	return &GitHub{API: "https://api.github.com", Web: "https://github.com", Token: token, Registry: registry,
		Client: &http.Client{Timeout: 30 * time.Second}, Waits: []time.Duration{2 * time.Second, 10 * time.Second}}
}

// do sends the request newReq makes, and sends it again after each of g.Waits while GitHub
// fails in a way that passes. The answer of the last try is returned as it came.
func (g *GitHub) do(ctx context.Context, newReq func() (*http.Request, error)) (*http.Response, error) {
	for try := 0; ; try++ {
		req, err := newReq()
		if err != nil {
			return nil, err
		}
		resp, err := g.Client.Do(req)
		wait, again := passing(resp, err)
		if !again || try >= len(g.Waits) || ctx.Err() != nil {
			return resp, err
		}
		if resp != nil {
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
			resp.Body.Close()
		}
		t := time.NewTimer(max(wait, g.Waits[try]))
		select {
		case <-ctx.Done():
			t.Stop()
			return nil, ctx.Err()
		case <-t.C:
		}
	}
}

// passing says whether a failed request may go through if sent again, and how long GitHub asked
// to wait before: a network error, a 5xx, or a rate limit whose wait is at most MaxWait.
func passing(resp *http.Response, err error) (time.Duration, bool) {
	switch {
	case err != nil:
		return 0, true
	case resp.StatusCode >= 500:
		return 0, true
	case !limited(resp, ""):
		return 0, false
	}
	var wait time.Duration
	if s, err := strconv.Atoi(resp.Header.Get("Retry-After")); err == nil {
		wait = time.Duration(s) * time.Second
	} else if resp.Header.Get("X-RateLimit-Remaining") == "0" {
		if reset, err := strconv.ParseInt(resp.Header.Get("X-RateLimit-Reset"), 10, 64); err == nil {
			wait = time.Until(time.Unix(reset, 0))
		}
	}
	return max(wait, 0), wait <= MaxWait
}

// limited says whether an answer is a rate limit of GitHub's, primary or secondary, rather than
// an answer about what was asked: a 429, or a 403 that says so in its headers or its text.
func limited(resp *http.Response, body string) bool {
	switch resp.StatusCode {
	case http.StatusTooManyRequests:
		return true
	case http.StatusForbidden:
		return resp.Header.Get("Retry-After") != "" || resp.Header.Get("X-RateLimit-Remaining") == "0" ||
			strings.Contains(strings.ToLower(body), "rate limit")
	}
	return false
}

// totalDownloads is the count on a package's page: "Total downloads" over the exact number
// in a title, whatever the page shows it rounded as.
var totalDownloads = regexp.MustCompile(`(?s)Total downloads</span>\s*<h3[^>]*title="(\d+)"`)

// Downloads is how many times image was pulled: a package of GitHub's container registry
// (ghcr.io/<owner>/<name>) of the owner of repository fullName, as the package's page under
// the repository counts it. 0 for an image elsewhere or a package the repository does not
// show; ErrNoCount for a page that shows no count, so that the count stays as it was.
func (g *GitHub) Downloads(ctx context.Context, fullName, image string) (int, error) {
	path, ok := strings.CutPrefix(image, "ghcr.io/")
	if !ok {
		return 0, nil
	}
	owner, name, ok := strings.Cut(path, "/")
	repoOwner, _, _ := strings.Cut(fullName, "/")
	if !ok || !strings.EqualFold(owner, repoOwner) {
		return 0, nil
	}
	page := g.Web + "/" + fullName + "/pkgs/container/" + url.PathEscape(name)
	resp, err := g.do(ctx, func() (*http.Request, error) {
		return http.NewRequestWithContext(ctx, http.MethodGet, page, nil)
	})
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return 0, nil
	}
	if resp.StatusCode != http.StatusOK {
		return 0, &apiError{Status: resp.StatusCode, Limited: limited(resp, "")}
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return 0, err
	}
	m := totalDownloads.FindSubmatch(data)
	if m == nil {
		return 0, ErrNoCount
	}
	n, err := strconv.Atoi(string(m[1]))
	if err != nil {
		return 0, ErrNoCount
	}
	return n, nil
}

// Fetch reads a public file (the official catalog) without the token, at most limit bytes,
// with the same tries again as every other request.
func (g *GitHub) Fetch(ctx context.Context, u string, limit int64) ([]byte, error) {
	resp, err := g.do(ctx, func() (*http.Request, error) {
		return http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	})
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s: HTTP %d", u, resp.StatusCode)
	}
	return io.ReadAll(io.LimitReader(resp.Body, limit))
}

// apiError is an answer of the API that is not a success. Limited is a rate limit: it says
// nothing of the repository or the release that was asked for.
type apiError struct {
	Status  int
	Body    string
	Limited bool
}

func (e *apiError) Error() string {
	if e.Limited {
		return fmt.Sprintf("github: HTTP %d, rate limit: %s", e.Status, e.Body)
	}
	return fmt.Sprintf("github: HTTP %d: %s", e.Status, e.Body)
}

// status is the HTTP status of an answer about what was asked, 0 for any other error: a 403 of
// a rate limit is no repository gone, and must not take its addons out of the registry.
func status(err error) int {
	var ae *apiError
	if errors.As(err, &ae) && !ae.Limited {
		return ae.Status
	}
	return 0
}

// call makes one request; out (when not nil) takes the JSON answer.
func (g *GitHub) call(ctx context.Context, method, path string, in, out any) error {
	var payload []byte
	if in != nil {
		var err error
		if payload, err = json.Marshal(in); err != nil {
			return err
		}
	}
	u := path
	if !strings.HasPrefix(path, "https://") && !strings.HasPrefix(path, "http://") {
		u = g.API + path
	}
	resp, err := g.do(ctx, func() (*http.Request, error) {
		var body io.Reader
		if payload != nil {
			body = bytes.NewReader(payload)
		}
		req, err := http.NewRequestWithContext(ctx, method, u, body)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Accept", "application/vnd.github+json")
		req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
		req.Header.Set("User-Agent", "mikan-community-indexer")
		if g.Token != "" {
			req.Header.Set("Authorization", "Bearer "+g.Token)
		}
		if payload != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		return req, nil
	})
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		text := strings.TrimSpace(string(data[:min(len(data), 300)]))
		return &apiError{Status: resp.StatusCode, Body: text, Limited: limited(resp, text)}
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(data, out)
}

// Search is every public repository with the topic, forks included (a fork is found only by
// its topic, as on AllayHub).
func (g *GitHub) Search(ctx context.Context, topic string) ([]Repo, error) {
	var all []Repo
	for page := 1; page <= 10; page++ {
		var res struct {
			Items []Repo `json:"items"`
		}
		q := url.QueryEscape("topic:" + topic + " fork:true is:public")
		if err := g.call(ctx, http.MethodGet, fmt.Sprintf("/search/repositories?q=%s&per_page=100&page=%d", q, page), nil, &res); err != nil {
			return nil, err
		}
		all = append(all, res.Items...)
		if len(res.Items) < 100 {
			break
		}
	}
	return all, nil
}

// RepoByID is the repository wherever it is now; nil when it is gone.
func (g *GitHub) RepoByID(ctx context.Context, id int64) (*Repo, error) {
	var r Repo
	err := g.call(ctx, http.MethodGet, fmt.Sprintf("/repositories/%d", id), nil, &r)
	if s := status(err); s == http.StatusNotFound || s == http.StatusForbidden || s == http.StatusUnavailableForLegalReasons {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &r, nil
}

type asset struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
	URL  string `json:"url"`
	Size int64  `json:"size"`
}

// Release is the latest release's addon file (mikan-addon.json, else index.json) and its
// signature (nil without one).
func (g *GitHub) Release(ctx context.Context, fullName string) (file, sig []byte, err error) {
	var rel struct {
		Assets []asset `json:"assets"`
	}
	err = g.call(ctx, http.MethodGet, "/repos/"+fullName+"/releases/latest", nil, &rel)
	if status(err) == http.StatusNotFound {
		return nil, nil, ErrNoRelease
	}
	if err != nil {
		return nil, nil, err
	}
	find := func(name string) *asset {
		for i, a := range rel.Assets {
			if a.Name == name {
				return &rel.Assets[i]
			}
		}
		return nil
	}
	for _, name := range []string{"mikan-addon.json", "index.json"} {
		f := find(name)
		if f == nil {
			continue
		}
		if file, err = g.download(ctx, fullName, *f, FileLimit); err != nil {
			return nil, nil, err
		}
		if s := find(name + ".sig"); s != nil {
			if sig, err = g.download(ctx, fullName, *s, SigLimit); err != nil {
				return nil, nil, err
			}
		}
		return file, sig, nil
	}
	return nil, nil, ErrNoRelease
}

// download reads a release asset through the API, at most limit bytes.
func (g *GitHub) download(ctx context.Context, fullName string, a asset, limit int64) ([]byte, error) {
	if a.Size > limit {
		return nil, fmt.Errorf("community: %s of %s is larger than %d bytes", a.Name, fullName, limit)
	}
	u := fmt.Sprintf("%s/repos/%s/releases/assets/%d", g.API, fullName, a.ID)
	resp, err := g.do(ctx, func() (*http.Request, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Accept", "application/octet-stream")
		req.Header.Set("User-Agent", "mikan-community-indexer")
		if g.Token != "" {
			req.Header.Set("Authorization", "Bearer "+g.Token)
		}
		return req, nil
	})
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, &apiError{Status: resp.StatusCode, Body: a.Name, Limited: limited(resp, "")}
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("community: %s of %s is larger than %d bytes", a.Name, fullName, limit)
	}
	return data, nil
}

// PullRequests are the registry's pull requests a run goes by, by head branch: Open the open
// ones, Rejected the ones closed unmerged with RejectedLabel (the newest of a branch).
type PullRequests struct {
	Open     map[string]int
	Rejected map[string]int
}

// PullRequests reads the registry's open and closed pull requests.
func (g *GitHub) PullRequests(ctx context.Context) (PullRequests, error) {
	prs := PullRequests{Open: map[string]int{}, Rejected: map[string]int{}}
	for _, state := range []string{"open", "closed"} {
		for page := 1; page <= 10; page++ {
			var list []struct {
				Number   int     `json:"number"`
				MergedAt *string `json:"merged_at"`
				Head     struct {
					Ref string `json:"ref"`
				} `json:"head"`
				Labels []struct {
					Name string `json:"name"`
				} `json:"labels"`
			}
			// Newest first: the first closed one of a branch is its latest.
			if err := g.call(ctx, http.MethodGet, fmt.Sprintf("/repos/%s/pulls?state=%s&sort=created&direction=desc&per_page=100&page=%d", g.Registry, state, page), nil, &list); err != nil {
				return PullRequests{}, err
			}
			for _, pr := range list {
				if state == "open" {
					prs.Open[pr.Head.Ref] = pr.Number
					continue
				}
				if _, seen := prs.Rejected[pr.Head.Ref]; seen || pr.MergedAt != nil {
					continue
				}
				for _, l := range pr.Labels {
					if strings.EqualFold(l.Name, RejectedLabel) {
						prs.Rejected[pr.Head.Ref] = pr.Number
					}
				}
			}
			if len(list) < 100 {
				break
			}
		}
	}
	return prs, nil
}

// commit makes one commit of the files on top of parent and returns its sha.
func (g *GitHub) commit(ctx context.Context, parent, message string, files Change) (string, error) {
	var c struct {
		Tree struct {
			SHA string `json:"sha"`
		} `json:"tree"`
	}
	if err := g.call(ctx, http.MethodGet, fmt.Sprintf("/repos/%s/git/commits/%s", g.Registry, parent), nil, &c); err != nil {
		return "", err
	}
	// A file is its content; a deletion is a null sha. GitHub refuses an item with both.
	tree := []map[string]any{}
	for _, path := range sortedPaths(files) {
		it := map[string]any{"path": path, "mode": "100644", "type": "blob"}
		if data := files[path]; data != nil {
			it["content"] = string(data)
		} else {
			it["sha"] = nil
		}
		tree = append(tree, it)
	}
	var t struct {
		SHA string `json:"sha"`
	}
	if err := g.call(ctx, http.MethodPost, fmt.Sprintf("/repos/%s/git/trees", g.Registry), map[string]any{"base_tree": c.Tree.SHA, "tree": tree}, &t); err != nil {
		return "", err
	}
	var nc struct {
		SHA string `json:"sha"`
	}
	if err := g.call(ctx, http.MethodPost, fmt.Sprintf("/repos/%s/git/commits", g.Registry), map[string]any{"message": message, "tree": t.SHA, "parents": []string{parent}}, &nc); err != nil {
		return "", err
	}
	return nc.SHA, nil
}

// CommitMain puts one commit on main on top of base, the commit the run read the registry
// at. If main moved since, the update is refused (no force) and the next run does it again.
func (g *GitHub) CommitMain(ctx context.Context, base, message string, files Change) (string, error) {
	sha, err := g.commit(ctx, base, message, files)
	if err != nil {
		return "", err
	}
	return sha, g.call(ctx, http.MethodPatch, fmt.Sprintf("/repos/%s/git/refs/heads/main", g.Registry), map[string]any{"sha": sha, "force": false}, nil)
}

// OpenReview puts the files on the review's branch, cut from base, and opens its pull request.
// A branch left from a closed pull request is reset.
func (g *GitHub) OpenReview(ctx context.Context, base string, r Review) error {
	sha, err := g.commit(ctx, base, r.Title, r.Files)
	if err != nil {
		return err
	}
	err = g.call(ctx, http.MethodPost, fmt.Sprintf("/repos/%s/git/refs", g.Registry), map[string]any{"ref": "refs/heads/" + r.Branch, "sha": sha}, nil)
	if status(err) == http.StatusUnprocessableEntity {
		err = g.call(ctx, http.MethodPatch, fmt.Sprintf("/repos/%s/git/refs/heads/%s", g.Registry, r.Branch), map[string]any{"sha": sha, "force": true}, nil)
	}
	if err != nil {
		return err
	}
	err = g.call(ctx, http.MethodPost, fmt.Sprintf("/repos/%s/pulls", g.Registry), map[string]any{"title": r.Title, "head": r.Branch, "base": "main", "body": r.Body}, nil)
	if status(err) == http.StatusUnprocessableEntity && strings.Contains(err.Error(), "already exists") {
		// A try before this one went through after all (or a pull request of the branch was
		// opened since the run read them): the branch it shows is the one just put.
		return nil
	}
	return err
}

// RefreshReview brings the open pull request number up to the review: when its branch no longer
// carries the review's files (the author released since), the branch is cut again from base
// with them and the pull request's text is written again. It says whether it changed anything.
func (g *GitHub) RefreshReview(ctx context.Context, base string, number int, r Review) (bool, error) {
	same, err := g.carries(ctx, r.Branch, r.Files)
	if err != nil || same {
		return false, err
	}
	sha, err := g.commit(ctx, base, r.Title, r.Files)
	if err != nil {
		return false, err
	}
	if err := g.call(ctx, http.MethodPatch, fmt.Sprintf("/repos/%s/git/refs/heads/%s", g.Registry, r.Branch), map[string]any{"sha": sha, "force": true}, nil); err != nil {
		return false, err
	}
	return true, g.call(ctx, http.MethodPatch, fmt.Sprintf("/repos/%s/pulls/%d", g.Registry, number), map[string]any{"title": r.Title, "body": r.Body}, nil)
}

// carries says whether the branch holds the files as a reviewer would see them: each snapshot
// the same addon and build (SameSnapshot), each deletion gone.
func (g *GitHub) carries(ctx context.Context, branch string, files Change) (bool, error) {
	for _, path := range sortedPaths(files) {
		segs := strings.Split(path, "/")
		for i, s := range segs {
			segs[i] = url.PathEscape(s)
		}
		var c struct {
			Content  string `json:"content"`
			Encoding string `json:"encoding"`
		}
		err := g.call(ctx, http.MethodGet, fmt.Sprintf("/repos/%s/contents/%s?ref=%s", g.Registry, strings.Join(segs, "/"), url.QueryEscape(branch)), nil, &c)
		switch {
		case status(err) == http.StatusNotFound:
			if files[path] != nil {
				return false, nil
			}
			continue
		case err != nil:
			return false, err
		case files[path] == nil:
			return false, nil
		}
		data, err := base64.StdEncoding.DecodeString(strings.ReplaceAll(c.Content, "\n", ""))
		if err != nil || c.Encoding != "base64" {
			return false, fmt.Errorf("community: %s on %s: not base64 content", path, branch)
		}
		if !SameSnapshot(data, files[path]) {
			return false, nil
		}
	}
	return true, nil
}

func sortedPaths(c Change) []string {
	out := make([]string, 0, len(c))
	for p := range c {
		out = append(out, p)
	}
	slices.Sort(out)
	return out
}
