package github

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

// RejectedLabel is the label a maintainer puts on a pull request of the indexer's when closing it
// unmerged: the change is turned down, and no pull request is opened for the repository again while
// the label stays. One closed without the label is opened again by the next run.
const RejectedLabel = "rejected"

// Review is a pull request for a person to look at. PR is the open one it is already in, 0 for none:
// the run brings that one up to the author's latest release instead of opening another.
type Review struct {
	Branch string
	Title  string
	Body   string
	Files  Change
	PR     int
}

// PullRequests are the registry's pull requests a run goes by, by their branch: the open ones, and
// those closed unmerged with RejectedLabel, where the newest of a branch speaks for it.
type PullRequests struct {
	Open     map[string]int
	Rejected map[string]int
}

type pullRequest struct {
	Number   int     `json:"number"`
	MergedAt *string `json:"merged_at"`
	Head     struct {
		Ref string `json:"ref"`
		// Repo is null once a fork is deleted.
		Repo *struct {
			FullName string `json:"full_name"`
		} `json:"repo"`
	} `json:"head"`
	Labels []struct {
		Name string `json:"name"`
	} `json:"labels"`
}

func (p pullRequest) rejected() bool {
	for _, l := range p.Labels {
		if strings.EqualFold(l.Name, RejectedLabel) {
			return p.MergedAt == nil
		}
	}
	return false
}

// PullRequests reads the pull requests from branches of the registry itself. One from a fork is not
// the indexer's, whatever its branch is called: a stranger could hold an addon back with it.
func (c *Client) PullRequests(ctx context.Context) (PullRequests, error) {
	prs := PullRequests{Open: map[string]int{}, Rejected: map[string]int{}}
	closed := map[string]bool{}
	for _, state := range []string{"open", "closed"} {
		for page := 1; page <= 10; page++ {
			var list []pullRequest
			// Newest first: the first closed one of a branch is its latest.
			path := fmt.Sprintf("/repos/%s/pulls?state=%s&sort=created&direction=desc&per_page=100&page=%d", c.Registry, state, page)
			if err := c.call(ctx, http.MethodGet, path, nil, &list); err != nil {
				return PullRequests{}, err
			}
			for _, pr := range list {
				branch := pr.Head.Ref
				switch {
				case pr.Head.Repo == nil || !strings.EqualFold(pr.Head.Repo.FullName, c.Registry):
				case state == "open":
					prs.Open[branch] = pr.Number
				case !closed[branch]:
					closed[branch] = true
					if pr.rejected() {
						prs.Rejected[branch] = pr.Number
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

// OpenReview puts the files on the review's branch, cut from base, and opens its pull request. A
// branch left from a closed pull request is reset.
func (c *Client) OpenReview(ctx context.Context, base string, r Review) error {
	sha, err := c.commit(ctx, base, r.Title, r.Files)
	if err != nil {
		return err
	}
	err = c.call(ctx, http.MethodPost, fmt.Sprintf("/repos/%s/git/refs", c.Registry), map[string]any{"ref": "refs/heads/" + r.Branch, "sha": sha}, nil)
	if status(err) == http.StatusUnprocessableEntity {
		err = c.setBranch(ctx, r.Branch, sha, true)
	}
	if err != nil {
		return err
	}
	err = c.call(ctx, http.MethodPost, fmt.Sprintf("/repos/%s/pulls", c.Registry),
		map[string]any{"title": r.Title, "head": r.Branch, "base": "main", "body": r.Body}, nil)
	if status(err) == http.StatusUnprocessableEntity && strings.Contains(err.Error(), "already exists") {
		// A try before this one went through after all: the branch it shows is the one just put.
		return nil
	}
	return err
}

// RefreshReview brings the open pull request r.PR up to the review. When its branch no longer has
// the review's files, the branch is cut again from base with them and the text is written again. It
// says whether it changed anything.
func (c *Client) RefreshReview(ctx context.Context, base string, r Review) (bool, error) {
	same, err := c.carries(ctx, r.Branch, r.Files)
	if err != nil || same {
		return false, err
	}
	sha, err := c.commit(ctx, base, r.Title, r.Files)
	if err != nil {
		return false, err
	}
	if err := c.setBranch(ctx, r.Branch, sha, true); err != nil {
		return false, err
	}
	return true, c.call(ctx, http.MethodPatch, fmt.Sprintf("/repos/%s/pulls/%d", c.Registry, r.PR), map[string]any{"title": r.Title, "body": r.Body}, nil)
}

// carries says whether the branch has the files as they are, and none of the deleted ones.
func (c *Client) carries(ctx context.Context, branch string, files Change) (bool, error) {
	for _, path := range files.Paths() {
		var file struct {
			Content  string `json:"content"`
			Encoding string `json:"encoding"`
		}
		err := c.call(ctx, http.MethodGet, fmt.Sprintf("/repos/%s/contents/%s?ref=%s", c.Registry, path, url.QueryEscape(branch)), nil, &file)
		if status(err) == http.StatusNotFound {
			if files[path] == nil {
				continue
			}
			return false, nil
		}
		if err != nil {
			return false, err
		}
		body, err := base64.StdEncoding.DecodeString(strings.ReplaceAll(file.Content, "\n", ""))
		if err != nil || file.Encoding != "base64" {
			return false, fmt.Errorf("%s of %s: no base64 content", path, branch)
		}
		if files[path] == nil || !bytes.Equal(body, files[path]) {
			return false, nil
		}
	}
	return true, nil
}
