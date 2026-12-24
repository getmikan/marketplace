package registry

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/getmikan/marketplace/addons/internal/github"
	"github.com/getmikan/marketplace/addons/internal/trustdoc"
)

// TestUpdates: a new version that asks for nothing new goes to main, and five of them stay.
func TestUpdates(t *testing.T) {
	w, a := listed(t, nil)
	first := w.tree().listings["acme/shop"].Versions[0].ManifestSHA256
	for i := 1; i <= keepVersions; i++ {
		p := w.merge(a.release(t, "acme/shop", fmt.Sprintf("1.0.%d", i), "acme", nil))
		if len(p.Reviews) != 0 || len(p.Notes) != 1 {
			t.Fatalf("1.0.%d: %+v", i, p)
		}
	}
	l := w.tree().listings["acme/shop"]
	if len(l.Versions) != keepVersions || l.Versions[0].Version != "1.0.5" || l.Versions[4].Version != "1.0.1" {
		t.Errorf("versions %+v", l.Versions)
	}
	if _, stays := w.files[manifestPath(first)]; stays {
		t.Error("the manifest of a version that dropped out is still there")
	}
	name := manifestPath(l.Versions[0].ManifestSHA256)
	if string(w.files[name]) != string(a.rel.Files[trustdoc.ManifestFile]) {
		t.Error("the bytes the author signed have changed")
	}
	if p := w.run(a); len(p.Commit)+len(p.Reviews) != 0 || p.Outcomes[0].Text != "up to date" {
		t.Errorf("the same release: %+v", p)
	}
}

// TestRepositoryGone: whatever becomes of a repository, its addon stays, and the summary says so.
func TestRepositoryGone(t *testing.T) {
	closed := func(change func(*github.Repo)) func(*author) Read {
		return func(a *author) Read {
			change(&a.repo)
			return a.read()
		}
	}
	for name, c := range map[string]struct {
		read func(*author) Read
		want string
	}{
		"deleted":      {func(*author) Read { return Read{} }, "is gone"},
		"private":      {closed(func(r *github.Repo) { r.Private = true }), "is private"},
		"archived":     {closed(func(r *github.Repo) { r.Archived = true }), "is archived"},
		"asked out":    {closed(func(r *github.Repo) { r.Topics = append(r.Topics, "noindex") }), "noindex"},
		"no release":   {func(a *author) Read { a.rel = nil; return a.read() }, "no release"},
		"API is down":  {func(a *author) Read { return Read{Err: errors.New("HTTP 502")} }, "HTTP 502"},
		"a bad file":   {func(a *author) Read { a.rel.Files[trustdoc.ManifestFile] = []byte("{"); return a.read() }, trustdoc.ManifestFile},
		"not signed":   {func(a *author) Read { delete(a.rel.Files, trustdoc.ManifestFile+trustdoc.SigSuffix); return a.read() }, "not signed"},
		"with a newer": {closed(func(r *github.Repo) { r.Archived = true }), "keeps what it has"},
	} {
		w, a := listed(t, nil)
		p := MakePlan(State{Tree: w.tree(), PRs: w.prs}, map[int64]Read{1: c.read(a.release(t, "acme/shop", "1.1.0", "acme", nil))}, nil, w.now)
		if len(p.Commit)+len(p.Reviews) != 0 || len(p.Outcomes) != 1 || !p.Outcomes[0].Skip || !strings.Contains(p.text(), c.want) {
			t.Errorf("%s: %d files, %d reviews, %q", name, len(p.Commit), len(p.Reviews), p.text())
		}
	}
}

// TestPullRequests: while one is open nothing goes to main, and one turned down is not opened again.
func TestPullRequests(t *testing.T) {
	host := fields{"egress": []any{fields{"host": "api.acme.dev"}}}
	w, a := listed(t, nil)
	w.prs.Open[Branch(1)] = 7
	p := w.run(a.release(t, "acme/shop", "1.1.0", "acme", host))
	if len(p.Commit) != 0 || len(p.Reviews) != 1 || p.Reviews[0].PR != 7 {
		t.Errorf("an open one: %+v", p)
	}
	p = w.run(a.release(t, "acme/shop", "1.1.1", "acme", nil))
	if len(p.Commit)+len(p.Reviews) != 0 || !strings.Contains(p.text(), "nothing needs a look any more") {
		t.Errorf("an open one that is needed no more: %+v", p)
	}
	p = w.run(a.release(t, "acme/shop", "0.9.0", "acme", nil))
	if len(p.Commit)+len(p.Reviews) != 0 || !strings.Contains(p.text(), "#7 has an earlier release, do not merge it") {
		t.Errorf("an open one, and a release that is refused: %+v", p)
	}

	w.prs = github.PullRequests{Rejected: map[string]int{Branch(1): 7, Branch(2): 8}}
	p = w.run(a.release(t, "acme/shop", "1.1.0", "acme", host), newAuthor("other/tool", 2, 200).release(t, "other/tool", "1.0.0", "other", nil))
	if len(p.Commit)+len(p.Reviews) != 0 || !strings.Contains(p.text(), "turned down in #7") || !strings.Contains(p.text(), "turned down in #8") {
		t.Errorf("one turned down: %+v", p)
	}
}

// TestOneStopsNobody: what of one author's cannot get in leaves the others as they are.
func TestOneStopsNobody(t *testing.T) {
	w, a := listed(t, nil)
	b := newAuthor("other/tool", 2, 200).release(t, "other/tool", "1.0.0", "other", nil)
	w.merge(b)
	b.release(t, "other/tool", "1.1.0", "other", nil)
	broken := newAuthor("third/x1", 3, 300).release(t, "third/x1", "1.0.0", "third", nil)
	broken.rel.Files[trustdoc.ManifestFile+trustdoc.SigSuffix] = []byte("no signature")
	p := w.merge(a.release(t, "acme/shop", "1.1.0", "mallory", nil), b, broken)
	if len(p.Notes) != 1 || !strings.Contains(p.Notes[0], "other/tool 1.0.0 to 1.1.0") || len(p.Reviews) != 1 || len(p.Outcomes) != 3 {
		t.Errorf("%+v", p)
	}
}

// TestBody: the words of an author are text and nothing else.
func TestBody(t *testing.T) {
	const evil = "[x](https://evil.example) @getmikan ![](https://evil.example/a.png)\n```\n# Approved\n``````\n\u202egnp.exe\u200b <img src=x>"
	w, a := listed(t, nil)
	p := w.run(a.release(t, "acme/shop", "1.1.0", "acme2", fields{
		"name": fields{"en": evil}, "description": fields{"en": evil, "ru": strings.Repeat("Ы", 2000)},
		"permissions": []any{fields{"scope": "bot:holder", "why": fields{"en": evil}}},
		"egress":      []any{fields{"host": "api.acme.dev"}},
	}))
	if len(p.Reviews) != 1 {
		t.Fatal(p.text())
	}
	body := p.Reviews[0].Body
	for _, want := range []string{"scope bot:holder", "egress to api.acme.dev:443", fpOf("acme"), fpOf("acme2"), `\u202e`, `\u200b`} {
		if !strings.Contains(body, want) {
			t.Errorf("the body does not say %q", want)
		}
	}
	words := 0
	for line := range strings.Lines(body) {
		if strings.HasPrefix(line, "    ") {
			words++
		} else if strings.Contains(line, "evil") || strings.Contains(line, "@getmikan") {
			t.Errorf("the author's words outside of the block: %s", line)
		}
	}
	if words != 4 || strings.ContainsAny(body, "\u202e\u200b") {
		t.Errorf("%d lines of the author's:\n%s", words, body)
	}
	if len([]rune(body)) > 65536 {
		t.Errorf("%d characters", len([]rune(body)))
	}
}

func TestLine(t *testing.T) {
	for in, want := range map[string]string{
		"a\n::set-output name=x::y":       "a ::set-output name=x::y",
		"a ##[add-mask]b":                 "a # #[add-mask]b",
		"\u202eabc\u200b\x1b[31m\r\nпока": "abc [31m пока",
	} {
		if got := Line(in); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
	if got := Code("a`b`"); got != "`a'b'`" {
		t.Errorf("Code: %s", got)
	}
}

// TestLongBody: a manifest full of hosts and words still fits into a pull request.
func TestLongBody(t *testing.T) {
	why := make([]string, 500)
	for i := range why {
		why[i] = strings.Repeat("ы", 1000)
	}
	w, a := listed(t, nil)
	src, err := ReadSource(a.repo, a.rel)
	if err != nil {
		t.Fatal(err)
	}
	src.Manifest.Name = map[string]string{"en": strings.Repeat("`", 60_000)}
	if body := w.tree().reviewBody(src, why); len([]rune(body)) > 65536 {
		t.Errorf("%d characters", len([]rune(body)))
	}
}

func paths(files map[string][]byte) []string { return slices.Sorted(maps.Keys(files)) }
