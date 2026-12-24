package registry

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/getmikan/marketplace/addons/internal/github"
)

// Read is what a run has read of a repository.
type Read struct {
	Repo   *github.Repo // nil: it is gone
	Source *Source
	Err    error // why there is no Source
}

// State is what a run goes by besides the repositories.
type State struct {
	Tree *Tree
	PRs  github.PullRequests
}

// Outcome is what a run made of one repository, a line of its log and of its summary: an author can
// always see why his addon is not in. Skip marks one that is left out, or left as it is, for a reason
// he may want to know. Text may have words of the author in it.
type Outcome struct {
	Repo string // owner/name
	Skip bool
	Text string
}

// Plan is what a run does: one commit to main, the pull requests to open or to bring up to date, and
// a word on every repository.
type Plan struct {
	Commit   github.Change
	Notes    []string // what the commit does, one line each
	Reviews  []github.Review
	Outcomes []Outcome
}

// Branch is the branch of the pull request of a repository: one at a time for each. The indexer of
// protocol v2 has branches of its own in the same repository.
func Branch(repoID int64) string { return fmt.Sprintf("community-v3/repo-%d", repoID) }

// MakePlan works out a run. known are the repositories the registry has addons of, read again, and
// found those the search turned up besides.
//
// A repository with an open pull request changes nothing on main until a maintainer merges or closes
// it: the run only brings the pull request up to the latest release. One closed unmerged with
// github.RejectedLabel is turned down, and the registry keeps what it has of the repository.
func MakePlan(st State, known, found map[int64]Read, now time.Time) Plan {
	r := run{tree: st.Tree, prs: st.PRs, now: now, plan: Plan{Commit: github.Change{}}}
	names := st.Tree.Repos()
	for _, id := range slices.Sorted(maps.Keys(names)) {
		if rd, read := known[id]; read {
			r.known(id, strings.TrimPrefix(names[id], "github.com/"), rd)
		}
	}
	for _, id := range slices.Sorted(maps.Keys(found)) {
		if _, have := names[id]; !have {
			r.found(found[id])
		}
	}
	slices.SortStableFunc(r.plan.Outcomes, func(a, b Outcome) int { return strings.Compare(strings.ToLower(a.Repo), strings.ToLower(b.Repo)) })
	return r.plan
}

// run is one run of MakePlan. tree is the registry with what the run commits: two repositories of one
// author may both bring the new key of his.
type run struct {
	tree *Tree
	prs  github.PullRequests
	now  time.Time
	plan Plan
}

func (r *run) say(repo string, skip bool, format string, args ...any) {
	r.plan.Outcomes = append(r.plan.Outcomes, Outcome{Repo: repo, Skip: skip, Text: fmt.Sprintf(format, args...)})
}

// known takes a repository the registry has an addon of, listed under name. Whatever has become of
// it, the addon stays: servers would stop one that is gone from the root.
func (r *run) known(id int64, name string, rd Read) {
	const kept = "the registry keeps what it has"
	switch {
	case rd.Repo == nil && rd.Err == nil:
		r.say(name, true, "the repository is gone: %s, and only a maintainer takes it out", kept)
	case rd.Err != nil:
		r.say(name, true, "%v: %s", rd.Err, kept)
	case rd.Repo.Closed() != "":
		r.say(rd.Repo.FullName, true, "%s: %s, and only a maintainer takes it out", rd.Repo.Closed(), kept)
	default:
		r.take(id, rd)
	}
}

// found takes a repository new to the registry.
func (r *run) found(rd Read) {
	switch {
	case rd.Repo == nil:
	case rd.Repo.Closed() != "":
		r.say(rd.Repo.FullName, true, "%s", rd.Repo.Closed())
	case rd.Err != nil:
		r.say(rd.Repo.FullName, true, "%v", rd.Err)
	default:
		r.take(rd.Repo.ID, rd)
	}
}

// take judges the release of a repository and puts what comes of it into the plan.
func (r *run) take(id int64, rd Read) {
	name, branch := rd.Repo.FullName, Branch(id)
	pr, pending := r.prs.Open[branch]
	if n, out := r.prs.Rejected[branch]; out && !pending {
		r.say(name, true, "turned down in #%d: the label %q comes off for another look", n, github.RejectedLabel)
		return
	}
	next, err := r.tree.judge(rd.Source, r.now)
	if err != nil {
		r.refuse(name, pr, err)
		return
	}
	switch {
	case len(next.files) == 0 || pending && len(next.why) == 0:
		r.idle(name, pr, next)
		return
	case !pending && len(next.why) == 0:
		r.commit(name, next)
		return
	}
	if _, err := r.after(next); err != nil {
		r.refuse(name, pr, err)
		return
	}
	r.plan.Reviews = append(r.plan.Reviews, github.Review{Branch: branch, PR: pr, Files: next.files,
		Title: "community v3: review " + name, Body: r.tree.reviewBody(rd.Source, next.why)})
	if pending {
		r.say(name, false, "#%d waits for a maintainer", pr)
		return
	}
	r.say(name, false, "pull request: %s", strings.Join(next.why, "; "))
}

// refuse says why nothing of the release is taken. A pull request that is open has an earlier one,
// which may be refused by now for the same reason.
func (r *run) refuse(name string, pr int, err error) {
	if pr != 0 {
		r.say(name, true, "#%d has an earlier release, do not merge it: %v", pr, err)
		return
	}
	r.say(name, true, "%v", err)
}

// idle is a repository with nothing to do for it, or one whose pull request asks for what the author
// has dropped since: main stays as it is until that is closed.
func (r *run) idle(name string, pr int, next proposal) {
	switch {
	case pr == 0:
		r.say(name, false, "up to date")
	case len(next.files) == 0:
		r.say(name, false, "#%d is open, and nothing in it is needed now: it can be closed", pr)
	default:
		r.say(name, false, "#%d is open, and nothing needs a look any more: once it is closed, the next run will %s", pr, next.note)
	}
}

func (r *run) commit(name string, next proposal) {
	tree, err := r.after(next)
	if err != nil {
		r.refuse(name, 0, err)
		return
	}
	r.tree = tree
	maps.Copy(r.plan.Commit, next.files)
	r.plan.Notes = append(r.plan.Notes, next.note)
	r.say(name, false, "%s", next.note)
}

// after is the registry with the proposal in it, which must be one a release can be made of: what one
// author uploads must not stop the registry for all.
func (r *run) after(next proposal) (*Tree, error) {
	tree, err := r.tree.with(next.files)
	if err == nil {
		err = tree.Check(r.now)
	}
	if err != nil {
		return nil, fmt.Errorf("the registry would not hold with it: %w", err)
	}
	return tree, nil
}
