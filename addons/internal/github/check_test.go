package github

import (
	"net/http"
	"testing"
)

// TestCommitChecks: a commit GitHub does not know is in no branch and has no check, and an answer
// that says neither is an error.
func TestCommitChecks(t *testing.T) {
	const repo = "/repos/Acme/shop/"
	client, _ := testClient(t, map[string]func(http.ResponseWriter, int){
		repo + "compare/aa...dev?":        text(`{"behind_by": 0}`),
		repo + "compare/bb...dev?":        text(`{"behind_by": 3}`),
		repo + "compare/cc...dev?":        text(`{}`),
		repo + "commits/aa/check-runs?":   text(`{"check_runs": [{"id": 9, "name": "bot", "status": "queued", "conclusion": null, "app": {"slug": "github-actions"}}, {"id": 3, "name": "bot", "status": "completed", "conclusion": "success", "app": {"slug": "github-actions"}}]}`),
		repo + "contents/a/b.go?":         text(`{"type": "file"}`),
		repo + "commits/down/check-runs?": func(w http.ResponseWriter, _ int) { http.Error(w, "no", http.StatusForbidden) },
	})
	ctx := t.Context()
	for commit, want := range map[string]struct{ held, failed bool }{"aa": {true, false}, "bb": {}, "cc": {false, true}, "unknown": {}} {
		if held, err := client.Holds(ctx, "Acme/shop", "dev", commit); held != want.held || (err != nil) != want.failed {
			t.Errorf("%s: held %v, %v", commit, held, err)
		}
	}
	if run, err := client.LastCheck(ctx, "Acme/shop", "aa", "bot"); err != nil || run == nil || run.ID != 9 || run.Passed() || run.State() != "queued" {
		t.Errorf("the newest run: %+v, %v", run, err)
	}
	if run, err := client.LastCheck(ctx, "Acme/shop", "unknown", "bot"); err != nil || run != nil {
		t.Errorf("no commit: %+v, %v", run, err)
	}
	if _, err := client.LastCheck(ctx, "Acme/shop", "down", "bot"); err == nil {
		t.Error("a refusal is taken for no check")
	}
	for file, want := range map[string]bool{"a/b.go": true, "a/c.go": false} {
		if has, err := client.HasFile(ctx, "Acme/shop", "aa", file); err != nil || has != want {
			t.Errorf("%s: %v, %v", file, has, err)
		}
	}
}
