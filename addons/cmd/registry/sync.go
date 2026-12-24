package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"

	"github.com/getmikan/marketplace/addons/internal/github"
	"github.com/getmikan/marketplace/addons/internal/registry"
)

func (c command) sync(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("sync", flag.ContinueOnError)
	root := rootFlag(fs)
	name := fs.String("registry", "getmikan/marketplace-community", "the registry's repository")
	base := fs.String("base", "", "the commit the checkout is at")
	dry := fs.Bool("dry-run", false, "say what would be done and change nothing")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *base == "" && !*dry {
		return errors.New("-base is required")
	}
	tree, err := registry.Load(*root)
	if err != nil {
		return err
	}
	if err := tree.Check(c.now()); err != nil {
		return err
	}
	gh := c.github(c.env(tokenSecret), *name)
	plan, err := c.plan(ctx, gh, tree)
	if err != nil {
		return err
	}
	c.report(plan)
	if *dry {
		return c.summarize(plan, true, nil)
	}
	failed, err := c.carryOut(ctx, gh, *base, plan)
	return errors.Join(err, c.summarize(plan, false, failed))
}

// plan reads the repositories. One that cannot be read changes nothing; without the pull requests or
// the search there is no run.
func (c command) plan(ctx context.Context, gh *github.Client, tree *registry.Tree) (registry.Plan, error) {
	prs, err := gh.PullRequests(ctx)
	if err != nil {
		return registry.Plan{}, err
	}
	known := map[int64]registry.Read{}
	for id := range tree.Repos() {
		repo, err := gh.RepoByID(ctx, id)
		if err != nil {
			known[id] = registry.Read{Err: err}
			continue
		}
		known[id] = read(ctx, gh, repo)
	}
	repos, err := gh.Search(ctx, registry.Topic)
	if err != nil {
		return registry.Plan{}, err
	}
	found := map[int64]registry.Read{}
	for _, repo := range repos {
		if _, have := known[repo.ID]; !have {
			found[repo.ID] = read(ctx, gh, &repo)
		}
	}
	return registry.MakePlan(registry.State{Tree: tree, PRs: prs}, known, found, c.now()), nil
}

// read reads the release of a repository, nothing when that is gone or closed.
func read(ctx context.Context, gh *github.Client, repo *github.Repo) registry.Read {
	rd := registry.Read{Repo: repo}
	if repo == nil || repo.Closed() != "" {
		return rd
	}
	rel, err := gh.Release(ctx, repo.FullName, registry.ReleaseFiles)
	if err != nil {
		rd.Err = err
		return rd
	}
	rd.Source, rd.Err = registry.ReadSource(*repo, rel)
	return rd
}

func (c command) report(p registry.Plan) {
	for _, o := range p.Outcomes {
		skip := ""
		if o.Skip {
			skip = "skip "
		}
		c.say("%s%s: %s", skip, o.Repo, o.Text)
	}
	for _, path := range p.Commit.Paths() {
		c.say("commit %s", path)
	}
	for _, r := range p.Reviews {
		c.say("review %s: %s (%d files)", r.Branch, r.Title, len(r.Files))
	}
}

// carryOut commits and opens the pull requests. Those are cut from the commit, on which they were
// worked out, so without it there are none: the next run begins anew. One that fails is told in the
// summary, tried again by the next run, and holds back neither the others nor the release.
func (c command) carryOut(ctx context.Context, gh *github.Client, base string, p registry.Plan) (failed []string, err error) {
	if len(p.Commit) > 0 {
		message := "chore: sync the registry of protocol v3\n\n" + strings.Join(p.Notes, "\n")
		if base, err = gh.CommitMain(ctx, base, message, p.Commit); err != nil {
			return []string{"the commit to main"}, fmt.Errorf("commit: %w", err)
		}
		c.say("committed %s", base)
	}
	for _, r := range p.Reviews {
		if err := c.review(ctx, gh, base, r); err != nil {
			line := registry.Line(fmt.Sprintf("review %s: %v", r.Branch, err))
			failed = append(failed, line)
			fmt.Fprintf(c.out, "::warning title=registry sync::%s\n", strings.ReplaceAll(line, "%", "%25"))
		}
	}
	return failed, nil
}

func (c command) review(ctx context.Context, gh *github.Client, base string, r github.Review) error {
	if r.PR == 0 {
		return gh.OpenReview(ctx, base, r)
	}
	changed, err := gh.RefreshReview(ctx, base, r)
	if changed {
		c.say("refreshed #%d: %s", r.PR, r.Title)
	}
	return err
}

// summarize writes the summary of the run on its page: a table of what it made of every repository,
// for an author who wants to know why his addon is not in. Nothing without a summary to write to.
func (c command) summarize(p registry.Plan, dry bool, failed []string) error {
	file := c.env(summaryFile)
	if file == "" {
		return nil
	}
	f, err := os.OpenFile(file, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	_, err = f.WriteString(summary(p, dry, failed))
	return errors.Join(err, f.Close())
}

func summary(p registry.Plan, dry bool, failed []string) string {
	var b strings.Builder
	b.WriteString("### Community sync, protocol v3")
	if dry {
		b.WriteString(" (dry run: nothing was changed)")
	}
	b.WriteString("\n\n| repository | what the run made of it |\n|---|---|\n")
	for _, o := range p.Outcomes {
		skip := ""
		if o.Skip {
			skip = "**skipped**: "
		}
		fmt.Fprintf(&b, "| %s | %s%s |\n", cell(o.Repo), skip, cell(o.Text))
	}
	writeLines(&b, "Committed to main", p.Notes)
	writeLines(&b, "Failed, tried again by the next run", failed)
	return b.String()
}

func writeLines(b *strings.Builder, title string, lines []string) {
	if len(lines) == 0 {
		return
	}
	fmt.Fprintf(b, "\n%s:\n", title)
	for _, line := range lines {
		fmt.Fprintf(b, "- %s\n", registry.Code(line))
	}
}

// cell is a text in a cell of a table, where a bar ends the cell even within code.
func cell(s string) string { return strings.ReplaceAll(registry.Code(s), "|", `\|`) }
