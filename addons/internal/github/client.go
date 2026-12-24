// Package github is the part of GitHub's REST API the registry of community addons needs: it finds
// the repositories of the authors, reads their latest releases, commits to the registry and opens
// its pull requests. The catalog asks it about the commit the bot is built from. The authors decide what it reads, so every answer has a limit of its own, and
// one over it is refused rather than cut.
package github

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const (
	// maxWait is the longest a request waits for GitHub to take it again: a rate limit that asks for
	// longer fails the request.
	maxWait = time.Minute
	// answerMax bounds an answer of the API: a page of a hundred repositories is under a megabyte.
	answerMax = 8 << 20
	userAgent = "mikan-registry-indexer"
)

// ErrTooLarge is an answer over its limit.
var ErrTooLarge = errors.New("github: the answer is too large")

// Client is the API with the workflow's token. API is the base (https://api.github.com; tests point
// it at a server of their own), Registry the registry's repository, owner/name. Waits are the pauses
// before each new try of a request that failed in a way that passes (the network, a 5xx, a rate limit
// that names a short wait): one failed answer does not end a run that comes again only hours later.
type Client struct {
	API      string
	Token    string
	Registry string
	HTTP     *http.Client
	Waits    []time.Duration
}

// New is the client of the registry's workflow.
func New(token, registry string) *Client {
	return &Client{API: "https://api.github.com", Token: token, Registry: registry,
		HTTP: &http.Client{Timeout: 30 * time.Second}, Waits: []time.Duration{2 * time.Second, 10 * time.Second}}
}

// apiError is an answer of the API that is not a success. Limited is a rate limit: it says nothing of
// the repository or the release that was asked for.
type apiError struct {
	Status  int
	Body    string
	Limited bool
}

func (e *apiError) Error() string {
	limit := ""
	if e.Limited {
		limit = ", rate limit"
	}
	return fmt.Sprintf("github: HTTP %d%s: %s", e.Status, limit, e.Body)
}

// status is the HTTP status of an answer about what was asked, 0 for any other error.
func status(err error) int {
	var ae *apiError
	if errors.As(err, &ae) && !ae.Limited {
		return ae.Status
	}
	return 0
}

// call makes one request for the path under the API; out, when not nil, takes the JSON answer.
func (c *Client) call(ctx context.Context, method, path string, in, out any) error {
	var payload []byte
	if in != nil {
		var err error
		if payload, err = json.Marshal(in); err != nil {
			return err
		}
	}
	body, err := c.fetch(ctx, method, path, "application/vnd.github+json", payload, answerMax)
	if err != nil || out == nil {
		return err
	}
	return json.Unmarshal(body, out)
}

// fetch makes one request and gives its answer of at most limit bytes.
func (c *Client) fetch(ctx context.Context, method, path, accept string, payload []byte, limit int64) ([]byte, error) {
	resp, err := c.do(ctx, func() (*http.Request, error) {
		req, err := http.NewRequestWithContext(ctx, method, c.API+path, bytes.NewReader(payload))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Accept", accept)
		req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
		req.Header.Set("User-Agent", userAgent)
		if c.Token != "" {
			req.Header.Set("Authorization", "Bearer "+c.Token)
		}
		if payload != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		return req, nil
	})
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		text := strings.TrimSpace(string(body[:min(len(body), 300)]))
		return nil, &apiError{Status: resp.StatusCode, Body: text, Limited: limited(resp, text)}
	}
	if int64(len(body)) > limit {
		return nil, fmt.Errorf("%w: over %d bytes", ErrTooLarge, limit)
	}
	return body, nil
}

// do sends the request newReq makes, and sends it again after each of c.Waits while GitHub fails in
// a way that passes. The answer of the last try is returned as it came.
func (c *Client) do(ctx context.Context, newReq func() (*http.Request, error)) (*http.Response, error) {
	for try := 0; ; try++ {
		req, err := newReq()
		if err != nil {
			return nil, err
		}
		resp, err := c.HTTP.Do(req)
		wait, again := passing(resp, err)
		if !again || try >= len(c.Waits) || ctx.Err() != nil {
			return resp, err
		}
		if resp != nil {
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
			resp.Body.Close()
		}
		t := time.NewTimer(max(wait, c.Waits[try]))
		select {
		case <-ctx.Done():
			t.Stop()
			return nil, ctx.Err()
		case <-t.C:
		}
	}
}

// passing says whether a failed request may go through if sent again, and how long GitHub asked to
// wait before: a network error, a 5xx, or a rate limit whose wait is at most maxWait.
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
		wait = time.Duration(min(s, 3600)) * time.Second
	} else if resp.Header.Get("X-RateLimit-Remaining") == "0" {
		if reset, err := strconv.ParseInt(resp.Header.Get("X-RateLimit-Reset"), 10, 64); err == nil {
			wait = time.Until(time.Unix(reset, 0))
		}
	}
	return max(wait, 0), wait <= maxWait
}

// limited says whether an answer is a rate limit of GitHub's, primary or secondary, rather than an
// answer about what was asked: a 429, or a 403 that says so in its headers or its text.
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
