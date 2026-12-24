package community

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sort"
	"strings"
)

// Repo is a GitHub repository as the indexer judges it.
type Repo struct {
	ID       int64    `json:"id"`
	FullName string   `json:"full_name"`
	Private  bool     `json:"private"`
	Archived bool     `json:"archived"`
	Template bool     `json:"is_template"`
	Topics   []string `json:"topics"`
	Stars    int      `json:"stargazers_count"`
	Owner    Account  `json:"owner"`
}

// Account is the GitHub account, a person's or an organization's, a repository belongs to.
type Account struct {
	ID int64 `json:"id"`
}

// Listed: the repository may be in the registry at all.
func (r Repo) Listed() bool { return r.Unlisted() == "" }

// Unlisted says why the repository may not be in the registry, "" when it may.
func (r Repo) Unlisted() string {
	switch {
	case r.Private:
		return "the repository is private"
	case r.Archived:
		return "the repository is archived"
	case r.Template:
		return "the repository is a template"
	case slices.Contains(r.Topics, NoIndex):
		return "the repository has the topic " + NoIndex
	}
	return ""
}

// Name is github.com/<owner>/<repo>, as a snapshot names it.
func (r Repo) Name() string { return "github.com/" + r.FullName }

// Read is what one repository gave in this run.
type Read struct {
	Repo *Repo // nil: the repository is gone (404)
	Doc  Doc
	Err  error // the release could not be read or used: nothing changes for it
	// Downloads are the pulls of the images of Doc, by image; an image missing from it could
	// not be counted this run and keeps the count it had.
	Downloads map[string]int
}

// RoundCount keeps two significant digits of a count of 100 or more: 12757 is 13000. A
// snapshot changes when the count does in a way a reader sees.
func RoundCount(n int) int {
	if n < 100 {
		return n
	}
	p := 1
	for n/p >= 100 {
		p *= 10
	}
	return (n + p/2) / p * p
}

// downloads is the count of e's image this run, or before when it could not be counted.
func (rd Read) downloads(e Entry, before int) int {
	if n, ok := rd.Downloads[e.Image]; ok {
		return RoundCount(n)
	}
	return before
}

// State is the registry as the indexer starts from it.
type State struct {
	Addons   []Addon      // the snapshots in the repository
	Revoked  []Revoked    // revoked.json
	Official []string     // the catalog's ids
	PRs      PullRequests // the registry's pull requests: the open ones, the turned down ones
}

// Change is files to write (nil: delete), by path.
type Change map[string][]byte

// Review is a pull request for a person to look at: an addon new to the registry, or what
// cannot go in by itself (another key, another repository name, a wide permission). PR is the
// open pull request it is already in, 0 for none: the run brings that one up to the author's
// latest release instead of opening another.
type Review struct {
	Branch string
	Title  string
	Body   string
	Files  Change
	PR     int
}

// Outcome is what a run made of one repository, a line of its log and its summary. Every
// repository the registry has or the search found gets one, so that an author can always see
// why theirs is not in. Skip marks a repository left out, or left as it is, for a reason its
// author may want to know.
type Outcome struct {
	Repo string // owner/name
	Skip bool
	Text string
}

// Plan is what a run does: one commit to main, the pull requests to open or bring up to date,
// and a word on every repository.
type Plan struct {
	Commit   Change
	Notes    []string // what the commit does, one line each
	Reviews  []Review
	Outcomes []Outcome
}

// Branch is the branch of the pull request of a repository: one at a time per repository.
func Branch(repoID int64) string { return fmt.Sprintf("community/repo-%d", repoID) }

// Encode is a snapshot as the registry keeps it.
func Encode(a Addon) []byte {
	data, _ := json.MarshalIndent(a, "", "  ")
	return append(data, '\n')
}

// SameSnapshot says whether two encoded snapshots are the same to a reviewer: the same addon,
// build, key and repository. The counts and the times may differ: a pull request is not cut
// again for a star.
func SameSnapshot(a, b []byte) bool {
	var x, y Addon
	if json.Unmarshal(a, &x) != nil || json.Unmarshal(b, &y) != nil {
		return false
	}
	for _, s := range []*Addon{&x, &y} {
		s.Stars, s.Downloads, s.AddedAt, s.UpdatedAt = 0, 0, 0, 0
	}
	return bytes.Equal(Encode(x), Encode(y))
}

// MakePlan works out the run. known are the repositories the registry has snapshots of, read
// again; found are the ones the topic search turned up that it has none of, read for the first
// time. now is the run's time (unix).
//
// A repository with an open pull request changes nothing on main until a maintainer merges or
// closes it; the run only brings the pull request up to the latest release, and the ids in it
// are the repository's, so that no other pull request can ask for them. One closed unmerged
// with RejectedLabel is turned down: no pull request is opened for it again.
func MakePlan(st State, known, found map[int64]Read, now int64) Plan {
	p := Plan{Commit: Change{}}
	byRepo := map[int64][]Addon{}
	taken := map[string]int64{} // id → the repository that holds it (0: the catalog's)
	for _, id := range append(slices.Clone(st.Official), Reserved...) {
		taken[id] = 0
	}
	for _, a := range st.Addons {
		byRepo[a.RepoID] = append(byRepo[a.RepoID], a)
		taken[a.ID] = a.RepoID
	}
	idx := Index{Revoked: st.Revoked}
	repoRevoked := func(r Repo) (Revoked, bool) { return idx.RevokedFor(Addon{Repo: r.Name()}) }
	say := func(repo string, skip bool, format string, args ...any) {
		p.Outcomes = append(p.Outcomes, Outcome{Repo: repo, Skip: skip, Text: fmt.Sprintf(format, args...)})
	}

	for _, id := range sortedKeys(byRepo) {
		have := byRepo[id]
		rd, ok := known[id]
		if !ok {
			continue
		}
		if rd.Repo == nil || !rd.Repo.Listed() {
			// Gone, archived, made private or asked out: its addons leave the registry.
			why := "the repository is gone"
			if rd.Repo != nil {
				why = rd.Repo.Unlisted()
			}
			for _, a := range have {
				p.Commit[a.Path()] = nil
				delete(taken, a.ID)
			}
			p.Notes = append(p.Notes, fmt.Sprintf("remove %s: the repository is gone or asked out", have[0].Repo))
			say(strings.TrimPrefix(have[0].Repo, "github.com/"), false, "removed from the registry: %s", why)
			continue
		}
		r := *rd.Repo
		pr, pending := st.PRs.Open[Branch(id)]
		if n, out := st.PRs.Rejected[Branch(id)]; out && !pending {
			say(r.FullName, true, "a change was turned down in #%d: the registry keeps what it has", n)
			continue
		}
		if rd.Err != nil {
			// A release that cannot be read changes nothing.
			say(r.FullName, true, "%v: the registry keeps what it has", rd.Err)
			continue
		}
		review := Review{Branch: Branch(id), Files: Change{}, PR: pr}
		commit := Change{}
		var notes, why []string
		whole := false
		if pin := have[0].Key; rd.Doc.Key != pin {
			why = append(why, keyChange(pin, rd.Doc.Key))
			whole = true
		}
		if was := ownerID(have); was != 0 && r.Owner.ID != 0 && r.Owner.ID != was {
			why = append(why, fmt.Sprintf("the repository belongs to **another account** (id %d, was %d)", r.Owner.ID, was))
			whole = true
		}
		if r.Name() != have[0].Repo {
			why = append(why, fmt.Sprintf("the repository is now **%s** (was %s)", r.Name(), have[0].Repo))
			whole = true
		}
		entries := map[string]Entry{}
		for _, e := range rd.Doc.Entries {
			entries[e.ID] = e
		}
		for _, a := range have {
			e, listed := entries[a.ID]
			delete(entries, a.ID)
			if !listed {
				if whole {
					review.Files[a.Path()] = nil
				} else {
					commit[a.Path()] = nil
					notes = append(notes, fmt.Sprintf("remove %s: no longer in %s", a.ID, a.Repo))
				}
				continue
			}
			next := advance(a, e, r, rd.Doc.Key, now)
			next.Downloads = rd.downloads(e, a.Downloads)
			wider := wide(e.Permissions, a.Permissions)
			if len(wider) > 0 {
				why = append(why, fmt.Sprintf("`%s` now asks for **%s**", a.ID, strings.Join(wider, ", ")))
			}
			if next.Path() != a.Path() {
				review.Files[a.Path()] = nil
			}
			switch {
			case whole || len(wider) > 0:
				review.Files[next.Path()] = Encode(next)
			case !slices.Equal(Encode(next), Encode(a)):
				commit[next.Path()] = Encode(next)
				if next.Digest != a.Digest {
					notes = append(notes, fmt.Sprintf("update %s %s → %s", a.ID, a.Version, next.Version))
				}
			}
		}
		// What the repository lists besides is new to the registry: a person looks at it first.
		var fresh []Addon
		skipped := slices.Clone(rd.Doc.Skipped)
		for _, eid := range slices.Sorted(maps.Keys(entries)) {
			if holder, held := taken[eid]; held && holder != id {
				skipped = append(skipped, Skip{eid, "id_taken"})
				continue
			}
			if _, out := idx.RevokedFor(Addon{Entry: Entry{ID: eid}}); out {
				skipped = append(skipped, Skip{eid, "revoked"})
				continue
			}
			a := snapshot(entries[eid], r, rd.Doc.Key, now)
			a.Downloads = rd.downloads(a.Entry, 0)
			fresh = append(fresh, a)
			taken[eid] = id
			review.Files[a.Path()] = Encode(a)
		}
		if len(fresh) > 0 {
			why = append(why, fmt.Sprintf("%d new addon(s)", len(fresh)))
		}
		if len(review.Files) > 0 {
			review.Title = fmt.Sprintf("community: review %s", r.FullName)
			review.Body = reviewBody(r, rd.Doc, why, skipped)
			p.Reviews = append(p.Reviews, review)
		}
		if pending {
			// The snapshots stay as they are until the pull request is merged or closed.
			if len(review.Files) == 0 {
				say(r.FullName, false, "#%d waits for a maintainer, though nothing in it is needed now: it can be closed", pr)
			} else {
				say(r.FullName, false, "#%d waits for a maintainer", pr)
			}
			continue
		}
		maps.Copy(p.Commit, commit)
		p.Notes = append(p.Notes, notes...)
		switch {
		case len(review.Files) > 0:
			say(r.FullName, false, "pull request: %s", strings.Join(why, "; "))
		case len(notes) > 0:
			say(r.FullName, false, "%s", strings.Join(notes, "; "))
		case len(commit) > 0:
			say(r.FullName, false, "stars, downloads or the owner's id updated")
		default:
			say(r.FullName, false, "up to date")
		}
	}

	// Repositories new to the registry: first the ones whose pull request is open, so that the
	// ids in it are theirs before another repository asks for them.
	for _, open := range []bool{true, false} {
		for _, id := range sortedKeys(found) {
			rd := found[id]
			pr, pending := st.PRs.Open[Branch(id)]
			if _, have := byRepo[id]; have || rd.Repo == nil || pending != open {
				continue
			}
			r := *rd.Repo
			if why := r.Unlisted(); why != "" {
				say(r.FullName, true, "%s", why)
				continue
			}
			if rv, out := repoRevoked(r); out {
				say(r.FullName, true, "revoked: %s", rv.Reason)
				continue
			}
			if n, out := st.PRs.Rejected[Branch(id)]; out && !pending {
				say(r.FullName, true, "turned down in #%d: the label %q comes off for another look", n, RejectedLabel)
				continue
			}
			if rd.Err != nil {
				say(r.FullName, true, "%v", rd.Err)
				continue
			}
			review := Review{Branch: Branch(id), Files: Change{}, PR: pr}
			var fresh []Addon
			skipped := slices.Clone(rd.Doc.Skipped)
			for _, e := range rd.Doc.Entries {
				if _, held := taken[e.ID]; held {
					skipped = append(skipped, Skip{e.ID, "id_taken"})
					continue
				}
				if _, out := idx.RevokedFor(Addon{Entry: e}); out {
					skipped = append(skipped, Skip{e.ID, "revoked"})
					continue
				}
				a := snapshot(e, r, rd.Doc.Key, now)
				a.Downloads = rd.downloads(e, 0)
				fresh = append(fresh, a)
				taken[e.ID] = id
				review.Files[a.Path()] = Encode(a)
			}
			switch {
			case len(fresh) == 0 && pending:
				say(r.FullName, false, "#%d waits for a maintainer, though nothing in it can be added now (%s): it can be closed", pr, skipList(skipped))
				continue
			case len(fresh) == 0:
				say(r.FullName, true, "nothing can be added: %s", skipList(skipped))
				continue
			case pending:
				say(r.FullName, false, "#%d waits for a maintainer", pr)
			default:
				say(r.FullName, false, "pull request: a repository new to the registry")
			}
			review.Title = fmt.Sprintf("community: add %s", r.FullName)
			review.Body = reviewBody(r, rd.Doc, []string{"a repository new to the registry"}, skipped)
			p.Reviews = append(p.Reviews, review)
		}
	}
	sort.Strings(p.Notes)
	sort.SliceStable(p.Outcomes, func(i, j int) bool {
		return strings.ToLower(p.Outcomes[i].Repo) < strings.ToLower(p.Outcomes[j].Repo)
	})
	return p
}

// skipList is the entries of a release that are left out, and why, in one line; an id is the
// author's text, kept in code.
func skipList(skipped []Skip) string {
	parts := make([]string, len(skipped))
	for i, s := range skipped {
		parts[i] = fmt.Sprintf("`%s` (%s)", strings.ReplaceAll(s.ID, "`", ""), s.Reason)
	}
	return strings.Join(parts, ", ")
}

// snapshot is a new addon in the registry.
func snapshot(e Entry, r Repo, key string, now int64) Addon {
	return Addon{Entry: e, Repo: r.Name(), RepoID: r.ID, OwnerID: r.Owner.ID, Key: key, Stars: r.Stars, AddedAt: now, UpdatedAt: now}
}

// advance is the snapshot after this run: the entry as the release has it now, the build it
// replaces kept as previous.
func advance(a Addon, e Entry, r Repo, key string, now int64) Addon {
	next := Addon{Entry: e, Repo: r.Name(), RepoID: r.ID, OwnerID: r.Owner.ID, Key: key, Stars: r.Stars, Previous: a.Previous, AddedAt: a.AddedAt, UpdatedAt: a.UpdatedAt}
	if next.OwnerID == 0 {
		next.OwnerID = a.OwnerID
	}
	if e.Digest != a.Digest {
		next.Previous = &Prior{Version: a.Version, Digest: a.Digest}
		next.UpdatedAt = now
	}
	return next
}

// ownerID is the account the snapshots of one repository name, 0 when none of them does.
func ownerID(have []Addon) int64 {
	for _, a := range have {
		if a.OwnerID != 0 {
			return a.OwnerID
		}
	}
	return 0
}

// wide is the wide permissions next asks for that before did not.
func wide(next, before []string) []string {
	var out []string
	for _, p := range Wide {
		if slices.Contains(next, p) && !slices.Contains(before, p) {
			out = append(out, p)
		}
	}
	return out
}

func keyChange(from, to string) string {
	switch {
	case from == "":
		return fmt.Sprintf("the release is now **signed** (key %s); it was not", Fingerprint(to))
	case to == "":
		return fmt.Sprintf("the release is **no longer signed** (was key %s)", Fingerprint(from))
	}
	return fmt.Sprintf("the release is signed with **another key**: %s (was %s)", Fingerprint(to), Fingerprint(from))
}

// reviewBody is what the reviewer reads: who, what it asks for, what it runs.
func reviewBody(r Repo, doc Doc, why []string, skipped []Skip) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Repository: https://%s (%d★)\n\n", r.Name(), r.Stars)
	if doc.Key != "" {
		fmt.Fprintf(&b, "Signed by key `%s`.\n\n", Fingerprint(doc.Key))
	} else {
		b.WriteString("**Not signed**: whoever controls the repository controls what panels are offered.\n\n")
	}
	b.WriteString("Why a review:\n")
	for _, w := range why {
		fmt.Fprintf(&b, "- %s\n", w)
	}
	b.WriteString("\n| id | kind | version | permissions | image |\n|---|---|---|---|---|\n")
	for _, e := range doc.Entries {
		perms := make([]string, len(e.Permissions))
		for i, p := range e.Permissions {
			perms[i] = p
			if slices.Contains(Wide, p) {
				perms[i] = "**" + p + "**"
			}
		}
		fmt.Fprintf(&b, "| `%s` | %s/%s | %s | %s | `%s@%s` |\n", e.ID, e.Kind, e.Mode, e.Version, strings.Join(perms, ", "), e.Image, e.Digest)
	}
	if len(skipped) > 0 {
		b.WriteString("\nLeft out:\n")
		for _, s := range skipped {
			fmt.Fprintf(&b, "- `%s`: %s\n", s.ID, s.Reason)
		}
	}
	b.WriteString("\nBefore merging:\n- [ ] the repository is the author's own work, not a copy of someone else's addon\n" +
		"- [ ] the image is built from this repository (a workflow in it pushes it)\n" +
		"- [ ] the permissions fit what the addon says it does\n" +
		"\nmikan lists community addons and does not vouch for them: merging is not a review of the code.\n")
	return b.String()
}

func sortedKeys[V any](m map[int64]V) []int64 {
	keys := make([]int64, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

// Fingerprint of an author's key as the panel shows it: the first 16 bytes of its SHA-256 in
// groups of four hex digits (addons.Fingerprint of mikan).
func Fingerprint(key string) string {
	pub, err := catalogKey(key)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(pub)
	h := hex.EncodeToString(sum[:16])
	var groups []string
	for i := 0; i < len(h); i += 4 {
		groups = append(groups, h[i:i+4])
	}
	return strings.Join(groups, ":")
}

// ErrLayout is a snapshot that is not where its id and repository put it.
var ErrLayout = errors.New("community: snapshot out of place")
