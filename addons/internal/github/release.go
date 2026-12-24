package github

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"time"
)

// noIndex is the topic that keeps a repository out of the registry whatever else it has.
const noIndex = "noindex"

// ErrNoRelease: the repository has no release that is out.
var ErrNoRelease = errors.New("the repository has no release")

// Repo is a repository as the registry judges it. ID and Owner.ID stay with it through a change of
// its names, which are anybody's to take once they are free.
type Repo struct {
	ID       int64    `json:"id"`
	FullName string   `json:"full_name"`
	Owner    Account  `json:"owner"`
	Private  bool     `json:"private"`
	Archived bool     `json:"archived"`
	Template bool     `json:"is_template"`
	Topics   []string `json:"topics"`
}

// Account is a person or an organization on GitHub.
type Account struct {
	ID    int64  `json:"id"`
	Login string `json:"login"`
}

// Name is the repository as the documents of the registry write it.
func (r Repo) Name() string { return "github.com/" + r.FullName }

// Closed says why nothing is read from the repository, "" when it is open to the registry.
func (r Repo) Closed() string {
	switch {
	case r.Private:
		return "the repository is private"
	case r.Archived:
		return "the repository is archived"
	case r.Template:
		return "the repository is a template"
	case slices.Contains(r.Topics, noIndex):
		return "the repository has the topic " + noIndex
	}
	return ""
}

// Search is every public repository with the topic, forks included.
func (c *Client) Search(ctx context.Context, topic string) ([]Repo, error) {
	var all []Repo
	q := url.QueryEscape("topic:" + topic + " fork:true is:public")
	for page := 1; page <= 10; page++ { // GitHub gives no more than a thousand
		var found struct {
			Items []Repo `json:"items"`
		}
		if err := c.call(ctx, http.MethodGet, fmt.Sprintf("/search/repositories?q=%s&per_page=100&page=%d", q, page), nil, &found); err != nil {
			return nil, err
		}
		all = append(all, found.Items...)
		if len(found.Items) < 100 {
			break
		}
	}
	return all, nil
}

// RepoByID is the repository wherever it is now, nil when it is gone.
func (c *Client) RepoByID(ctx context.Context, id int64) (*Repo, error) {
	var r Repo
	err := c.call(ctx, http.MethodGet, fmt.Sprintf("/repositories/%d", id), nil, &r)
	switch status(err) {
	case http.StatusNotFound, http.StatusForbidden, http.StatusUnavailableForLegalReasons:
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &r, nil
}

// Release is the latest release of a repository, with the files of it that were asked for.
type Release struct {
	// PublishedAt is when it came out, by GitHub's clock.
	PublishedAt time.Time
	Files       map[string][]byte
}

// Release reads the latest release of the repository. limits names the files to read, each with
// the most bytes it may have; one the release does not have is left out.
func (c *Client) Release(ctx context.Context, fullName string, limits map[string]int64) (*Release, error) {
	var latest struct {
		PublishedAt time.Time `json:"published_at"`
		Assets      []struct {
			ID   int64  `json:"id"`
			Name string `json:"name"`
		} `json:"assets"`
	}
	err := c.call(ctx, http.MethodGet, "/repos/"+fullName+"/releases/latest", nil, &latest)
	if status(err) == http.StatusNotFound {
		return nil, ErrNoRelease
	}
	if err != nil {
		return nil, err
	}
	rel := &Release{PublishedAt: latest.PublishedAt, Files: map[string][]byte{}}
	for _, a := range latest.Assets {
		limit, wanted := limits[a.Name]
		if !wanted {
			continue
		}
		body, err := c.fetch(ctx, http.MethodGet, fmt.Sprintf("/repos/%s/releases/assets/%d", fullName, a.ID), "application/octet-stream", nil, limit)
		if err != nil {
			return nil, fmt.Errorf("%s of the release: %w", a.Name, err)
		}
		rel.Files[a.Name] = body
	}
	return rel, nil
}
