package github

import (
	"cmp"
	"context"
	"fmt"
	"net/http"
	"net/url"
	"slices"
)

// Actions is the app whose check runs are the jobs of the repository's own workflows. Any other app
// may give its check any name.
const Actions = "github-actions"

// CheckRun is a run of a check on a commit.
type CheckRun struct {
	ID         int64  `json:"id"`
	Name       string `json:"name"`
	Status     string `json:"status"`
	Conclusion string `json:"conclusion"`
	App        struct {
		Slug string `json:"slug"`
	} `json:"app"`
}

// Passed says whether the check is over and has nothing against the commit.
func (r CheckRun) Passed() bool { return r.Status == "completed" && r.Conclusion == "success" }

// State is the conclusion, or the status of a run that has none yet.
func (r CheckRun) State() string { return cmp.Or(r.Conclusion, r.Status) }

// Holds says whether the branch of the repository has the commit in its history. GitHub gives a
// commit by its sha from any fork as well, so that it is found there says nothing.
func (c *Client) Holds(ctx context.Context, fullName, branch, commit string) (bool, error) {
	var diff struct {
		BehindBy *int `json:"behind_by"`
	}
	// The first page has the diffs of up to 300 files with it, the second has none.
	path := fmt.Sprintf("/repos/%s/compare/%s...%s?per_page=1&page=2", fullName, url.PathEscape(commit), url.PathEscape(branch))
	err := c.call(ctx, http.MethodGet, path, nil, &diff)
	switch {
	case status(err) == http.StatusNotFound: // no such commit, or no history in common
		return false, nil
	case err != nil:
		return false, err
	case diff.BehindBy == nil:
		return false, fmt.Errorf("github: the comparison of %s with %s does not say how far it is behind", branch, commit)
	}
	return *diff.BehindBy == 0, nil
}

// LastCheck is the newest run of the job name of the repository's workflows on the commit, nil when
// there is none.
func (c *Client) LastCheck(ctx context.Context, fullName, commit, name string) (*CheckRun, error) {
	var found struct {
		CheckRuns []CheckRun `json:"check_runs"`
	}
	path := fmt.Sprintf("/repos/%s/commits/%s/check-runs?check_name=%s&per_page=100", fullName, url.PathEscape(commit), url.QueryEscape(name))
	err := c.call(ctx, http.MethodGet, path, nil, &found)
	if status(err) == http.StatusNotFound || status(err) == http.StatusUnprocessableEntity { // no such commit
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	runs := slices.DeleteFunc(found.CheckRuns, func(r CheckRun) bool { return r.Name != name || r.App.Slug != Actions })
	if len(runs) == 0 {
		return nil, nil
	}
	newest := slices.MaxFunc(runs, func(a, b CheckRun) int { return cmp.Compare(a.ID, b.ID) })
	return &newest, nil
}

// HasFile says whether the commit of the repository has the file.
func (c *Client) HasFile(ctx context.Context, fullName, commit, file string) (bool, error) {
	var found struct {
		Type string `json:"type"`
	}
	err := c.call(ctx, http.MethodGet, fmt.Sprintf("/repos/%s/contents/%s?ref=%s", fullName, file, url.QueryEscape(commit)), nil, &found)
	if status(err) == http.StatusNotFound {
		return false, nil
	}
	return err == nil && found.Type == "file", err
}
