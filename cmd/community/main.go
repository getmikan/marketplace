// community keeps the registry of community addons, getmikan/marketplace-community (used by
// its workflow). The registry's README says what it is; internal/community how.
//
//	GITHUB_TOKEN=… community sync -root registry -registry getmikan/marketplace-community -base <sha> [-dry-run]
//	    reads again the repositories the registry has, finds new ones by the mikan-addon
//	    topic, commits what may go in by itself to main, opens a pull request for the rest
//	    and brings the open ones up to the authors' latest releases; it says what it made of
//	    every repository, in the log and in the run's summary (GITHUB_STEP_SUMMARY)
//	community check -root registry
//	    checks every snapshot and revoked.json
//	MARKETPLACE_COMMUNITY_KEY="$(cat community.pem)" [MARKETPLACE_SIGNING_KEY="$(cat release.pem)"] community build -root registry -out dist
//	    writes dist/index.json and dist/index.json.sig2 (the registry's key, in its context), and
//	    dist/index.json.sig (the release key, for panels before 0.5.1.1) when that key is given
//	community verify dist/index.json
//	    checks dist/index.json.sig2 with the registry's public key (or -key), and
//	    dist/index.json.sig with the release key's (or -legacy-key) when it is there
//	community same new/index.json old/index.json
//	    prints "same" when the two list the same addons and revocations, else "changed"
package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/getmikan/marketplace/internal/catalog"
	"github.com/getmikan/marketplace/internal/community"
)

// CatalogURL is the official catalog, whose ids no community addon may take.
const CatalogURL = "https://github.com/getmikan/marketplace/releases/latest/download/index.json"

func main() {
	if err := run(context.Background(), os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "community:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, out io.Writer) error {
	if len(args) == 0 {
		return errors.New("usage: community sync|check|build|verify|same …")
	}
	switch args[0] {
	case "sync":
		return syncCmd(ctx, args[1:], out)
	case "check":
		return check(ctx, args[1:], out)
	case "build":
		return build(ctx, args[1:], out)
	case "verify":
		return verify(args[1:], out)
	case "same":
		return same(args[1:], out)
	}
	return fmt.Errorf("unknown command %q", args[0])
}

// officialIDs is the ids of the signed catalog, read from a file (and its signature next to it)
// or the URL: by the catalog's key (index.json.sig2), or, for a catalog from before that key,
// by the release key (index.json.sig).
func officialIDs(ctx context.Context, src string) ([]string, error) {
	read := func(name string, limit int64) ([]byte, error) {
		if strings.HasPrefix(src, "https://") {
			return fetch(ctx, name, limit)
		}
		return os.ReadFile(name)
	}
	data, err := read(src, 1<<20)
	if err != nil {
		return nil, fmt.Errorf("catalog: %w", err)
	}
	var idx catalog.Index
	if sig, err := read(src+catalog.SigSuffix, 4096); err == nil {
		pub, err := catalog.Key(catalog.PublicKey)
		if err != nil {
			return nil, err
		}
		if idx, err = catalog.Open(data, string(sig), pub); err != nil {
			return nil, err
		}
	} else {
		sig, err := read(src+".sig", 4096)
		if err != nil {
			return nil, fmt.Errorf("catalog: %w", err)
		}
		pub, err := catalog.Key(catalog.LegacyKey)
		if err != nil {
			return nil, err
		}
		if idx, err = catalog.Verify(data, string(sig), pub); err != nil {
			return nil, err
		}
	}
	ids := make([]string, len(idx.Adapters))
	for i, e := range idx.Adapters {
		ids[i] = e.ID
	}
	return ids, nil
}

// fetch reads a public URL, again after a failure that passes (a 504 of GitHub's must not cost
// a run).
func fetch(ctx context.Context, url string, limit int64) ([]byte, error) {
	return community.NewGitHub("", "").Fetch(ctx, url, limit)
}

// source is what the sync reads from GitHub; *community.GitHub is it, the tests have their own.
type source interface {
	Search(ctx context.Context, topic string) ([]community.Repo, error)
	RepoByID(ctx context.Context, id int64) (*community.Repo, error)
	Release(ctx context.Context, fullName string) (file, sig []byte, err error)
	Downloads(ctx context.Context, fullName, image string) (int, error)
	PullRequests(ctx context.Context) (community.PullRequests, error)
	CommitMain(ctx context.Context, base, message string, files community.Change) (string, error)
	OpenReview(ctx context.Context, base string, r community.Review) error
	RefreshReview(ctx context.Context, base string, number int, r community.Review) (bool, error)
}

func syncCmd(ctx context.Context, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("sync", flag.ContinueOnError)
	root := fs.String("root", ".", "a checkout of the registry")
	registry := fs.String("registry", "getmikan/marketplace-community", "the registry's repository")
	base := fs.String("base", "", "the commit the checkout is at")
	cat := fs.String("catalog", CatalogURL, "the official catalog: its URL, or a file with its .sig")
	dry := fs.Bool("dry-run", false, "print what would be done, change nothing")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *base == "" && !*dry {
		return errors.New("-base is required")
	}
	official, err := officialIDs(ctx, *cat)
	if err != nil {
		return err
	}
	var summary io.Writer
	if path := os.Getenv("GITHUB_STEP_SUMMARY"); path != "" {
		f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
		if err != nil {
			return err
		}
		defer f.Close()
		summary = f
	}
	return sync(ctx, community.NewGitHub(os.Getenv("GITHUB_TOKEN"), *registry), *root, *base, official, *dry, time.Now().Unix(), out, summary)
}

// sync makes one run. Only a failure to read what the run goes by, or to commit to main, fails
// it: a pull request that could not be opened or brought up to date is told in the log and
// the summary and tried again by the next run, and does not hold back the publishing of what
// went to main.
func sync(ctx context.Context, gh source, root, base string, official []string, dry bool, now int64, out, summary io.Writer) error {
	addons, revoked, err := community.Load(root)
	if err != nil {
		return err
	}
	prs, err := gh.PullRequests(ctx)
	if err != nil {
		return err
	}
	read := func(r *community.Repo, pin string) community.Read {
		rd := community.Read{Repo: r}
		if r == nil || !r.Listed() {
			return rd
		}
		file, sig, err := gh.Release(ctx, r.FullName)
		if err == nil {
			rd.Doc, err = community.ParseDoc(file, sig, pin)
		}
		if err != nil {
			// The plan says it, with every other repository's outcome.
			rd.Err = err
			return rd
		}
		// A count that cannot be had this run is left out: the snapshot keeps the one it had.
		rd.Downloads = map[string]int{}
		for _, e := range rd.Doc.Entries {
			if _, done := rd.Downloads[e.Image]; done {
				continue
			}
			n, err := gh.Downloads(ctx, r.FullName, e.Image)
			if err != nil {
				fmt.Fprintf(out, "downloads of %s: %v\n", e.Image, err)
				continue
			}
			rd.Downloads[e.Image] = n
		}
		return rd
	}
	known := map[int64]community.Read{}
	for _, a := range addons {
		if _, done := known[a.RepoID]; done {
			continue
		}
		r, err := gh.RepoByID(ctx, a.RepoID)
		if err != nil {
			// The API failing says nothing of the repository: it stays as it is.
			known[a.RepoID] = community.Read{Repo: &community.Repo{ID: a.RepoID, FullName: strings.TrimPrefix(a.Repo, "github.com/")}, Err: err}
			continue
		}
		known[a.RepoID] = read(r, a.Key)
	}
	repos, err := gh.Search(ctx, community.Topic)
	if err != nil {
		return err
	}
	found := map[int64]community.Read{}
	for _, r := range repos {
		if _, have := known[r.ID]; have {
			continue
		}
		found[r.ID] = read(&r, "")
	}
	p := community.MakePlan(community.State{Addons: addons, Revoked: revoked, Official: official, PRs: prs}, known, found, now)
	for _, o := range p.Outcomes {
		if o.Skip {
			fmt.Fprintf(out, "skip %s: %s\n", o.Repo, o.Text)
		} else {
			fmt.Fprintf(out, "%s: %s\n", o.Repo, o.Text)
		}
	}
	for _, r := range p.Reviews {
		if r.PR != 0 {
			fmt.Fprintf(out, "review %s: #%d, %s (%d files)\n", r.Branch, r.PR, r.Title, len(r.Files))
		} else {
			fmt.Fprintf(out, "review %s: %s (%d files)\n", r.Branch, r.Title, len(r.Files))
		}
	}
	if dry {
		for _, path := range sortedPaths(p.Commit) {
			fmt.Fprintf(out, "commit %s\n", path)
		}
		return summarize(summary, p, true, nil)
	}
	var errs []error
	if len(p.Commit) > 0 {
		msg := "chore: sync community index\n\n" + strings.Join(p.Notes, "\n")
		sha, err := gh.CommitMain(ctx, base, msg, p.Commit)
		if err != nil {
			errs = append(errs, fmt.Errorf("commit: %w", err))
		} else {
			fmt.Fprintf(out, "committed %s\n", sha)
		}
	}
	var failed []string
	for _, r := range p.Reviews {
		// A review is cut from the commit the run read: the sync commit, if any, is not in it,
		// and touches other files.
		if r.PR == 0 {
			err = gh.OpenReview(ctx, base, r)
		} else {
			var changed bool
			if changed, err = gh.RefreshReview(ctx, base, r.PR, r); changed {
				fmt.Fprintf(out, "refreshed #%d: %s\n", r.PR, r.Title)
			}
		}
		if err != nil {
			line := fmt.Sprintf("review %s: %v", r.Branch, err)
			failed = append(failed, line)
			// A warning on the run's page; the next run tries again.
			fmt.Fprintf(out, "::warning title=community sync::%s\n", escapeCommand(line))
		}
	}
	return errors.Join(append(errs, summarize(summary, p, false, failed))...)
}

// escapeCommand makes a line safe as the message of a workflow command (::warning::).
func escapeCommand(s string) string {
	return strings.NewReplacer("%", "%25", "\r", "%0D", "\n", "%0A").Replace(s)
}

// summarize writes the run's summary for its page on GitHub: a table of what the run made of
// every repository, for an author who wants to know why theirs is not in without reading the
// log. Nothing when there is no summary to write to.
func summarize(w io.Writer, p community.Plan, dry bool, failed []string) error {
	if w == nil {
		return nil
	}
	var b strings.Builder
	b.WriteString("### Community sync")
	if dry {
		b.WriteString(" (dry run: nothing was changed)")
	}
	b.WriteString("\n\n")
	if len(p.Outcomes) == 0 {
		b.WriteString("No repository has the topic `" + community.Topic + "`.\n")
	} else {
		b.WriteString("| repository | what the run made of it |\n|---|---|\n")
		for _, o := range p.Outcomes {
			text := cell(o.Text)
			if o.Skip {
				text = "**skipped**: " + text
			}
			fmt.Fprintf(&b, "| [%s](https://github.com/%s) | %s |\n", cell(o.Repo), o.Repo, text)
		}
	}
	if len(p.Notes) > 0 {
		b.WriteString("\nCommitted to main:\n")
		for _, n := range p.Notes {
			fmt.Fprintf(&b, "- %s\n", cell(n))
		}
	}
	if len(failed) > 0 {
		b.WriteString("\nFailed, tried again by the next run:\n")
		for _, f := range failed {
			fmt.Fprintf(&b, "- %s\n", cell(f))
		}
	}
	_, err := io.WriteString(w, b.String())
	return err
}

// cell is text in a table cell of the summary: one line, no column break, no HTML.
func cell(s string) string {
	return strings.NewReplacer("|", "\\|", "\r", " ", "\n", " ", "&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(s)
}

func sortedPaths(c community.Change) []string {
	out := make([]string, 0, len(c))
	for p := range c {
		out = append(out, p)
	}
	slices.Sort(out)
	return out
}

func buildIndex(ctx context.Context, root, cat string) (community.Index, error) {
	addons, revoked, err := community.Load(root)
	if err != nil {
		return community.Index{}, err
	}
	official, err := officialIDs(ctx, cat)
	if err != nil {
		return community.Index{}, err
	}
	return community.Build(addons, revoked, official, time.Now())
}

func check(ctx context.Context, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("check", flag.ContinueOnError)
	root := fs.String("root", ".", "a checkout of the registry")
	cat := fs.String("catalog", CatalogURL, "the official catalog: its URL, or a file with its .sig")
	if err := fs.Parse(args); err != nil {
		return err
	}
	idx, err := buildIndex(ctx, *root, *cat)
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "ok: %d addons, %d revoked\n", len(idx.Addons), len(idx.Revoked))
	return nil
}

func build(ctx context.Context, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("build", flag.ContinueOnError)
	root := fs.String("root", ".", "a checkout of the registry")
	outDir := fs.String("out", "dist", "output directory")
	cat := fs.String("catalog", CatalogURL, "the official catalog: its URL, or a file with its .sig")
	if err := fs.Parse(args); err != nil {
		return err
	}
	key, err := catalog.PrivateKey(os.Getenv("MARKETPLACE_COMMUNITY_KEY"))
	if err != nil {
		return fmt.Errorf("MARKETPLACE_COMMUNITY_KEY: %w", err)
	}
	// The release key's signature is for the panels before 0.5.1.1, which read only that one:
	// made while the secret is still given.
	var legacy ed25519.PrivateKey
	if pemText := os.Getenv("MARKETPLACE_SIGNING_KEY"); pemText != "" {
		if legacy, err = catalog.PrivateKey(pemText); err != nil {
			return fmt.Errorf("MARKETPLACE_SIGNING_KEY: %w", err)
		}
	}
	idx, err := buildIndex(ctx, *root, *cat)
	if err != nil {
		return err
	}
	data, err := json.MarshalIndent(idx, "", "  ")
	if err != nil {
		return err
	}
	sig := community.SignIn(data, key)
	// The file must pass the checks a panel makes.
	if _, err := community.Open(data, sig, key.Public().(ed25519.PublicKey), nil); err != nil {
		return err
	}
	files := map[string][]byte{"index.json": data, "index.json" + catalog.SigSuffix: []byte(sig + "\n")}
	if legacy != nil {
		files["index.json.sig"] = []byte(community.Sign(data, legacy) + "\n")
	}
	if err := os.MkdirAll(*outDir, 0o755); err != nil {
		return err
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(*outDir, name), content, 0o644); err != nil {
			return err
		}
	}
	fmt.Fprintf(out, "index: %d addons, %d revoked\n", len(idx.Addons), len(idx.Revoked))
	return nil
}

func verify(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("verify", flag.ContinueOnError)
	pubB64 := fs.String("key", community.PublicKey, "the registry's public key, raw Ed25519 in base64")
	legacyB64 := fs.String("legacy-key", catalog.LegacyKey, "the release key, raw Ed25519 in base64, for index.json.sig")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return errors.New("usage: community verify [-key base64] [-legacy-key base64] dist/index.json")
	}
	data, err := os.ReadFile(fs.Arg(0))
	if err != nil {
		return err
	}
	sig, err := os.ReadFile(fs.Arg(0) + catalog.SigSuffix)
	if err != nil {
		return err
	}
	pub, err := catalog.Key(*pubB64)
	if err != nil {
		return err
	}
	idx, err := community.Open(data, string(sig), pub, nil)
	if err != nil {
		return err
	}
	// The release key's signature, when it was made, must hold too: the panels before 0.5.1.1
	// read only that one.
	if legacySig, err := os.ReadFile(fs.Arg(0) + ".sig"); err == nil {
		legacy, err := catalog.Key(*legacyB64)
		if err != nil {
			return err
		}
		if _, err := community.Verify(data, string(legacySig), legacy, nil); err != nil {
			return fmt.Errorf("index.json.sig: %w", err)
		}
	}
	for _, a := range idx.Addons {
		fmt.Fprintf(out, "ok: %s %s %s %s@%s\n", a.ID, a.Version, a.Repo, a.Image, a.Digest)
	}
	for _, r := range idx.Revoked {
		fmt.Fprintf(out, "revoked: %s%s %s\n", r.ID, r.Repo, r.At)
	}
	return nil
}

func same(args []string, out io.Writer) error {
	if len(args) != 2 {
		return errors.New("usage: community same new/index.json old/index.json")
	}
	var idx [2]community.Index
	for i, f := range args {
		data, err := os.ReadFile(f)
		if err != nil {
			return err
		}
		if err := json.NewDecoder(bytes.NewReader(data)).Decode(&idx[i]); err != nil {
			return fmt.Errorf("%s: %w", f, err)
		}
	}
	if community.SameContent(idx[0], idx[1]) {
		fmt.Fprintln(out, "same")
	} else {
		fmt.Fprintln(out, "changed")
	}
	return nil
}
