package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"

	"github.com/getmikan/marketplace/addons/internal/github"
	"github.com/getmikan/marketplace/addons/internal/official"
	"github.com/getmikan/marketplace/addons/internal/trustdoc"
)

// checkTimeout bounds all the questions to GitHub together, with their new tries.
const checkTimeout = 5 * time.Minute

// check holds every addon of the repository to the contract and says what each asks for anew, in
// Markdown for the summary of a run.
func (c command) check(args []string) error {
	fs := flag.NewFlagSet("check", flag.ContinueOnError)
	root, key := rootFlag(fs), keyFlag(fs)
	previous := fs.String("previous", "", "the directory with the files of the last release; without it an addon counts as new")
	offline := fs.Bool("offline", false, "ask GitHub nothing about the commit of the bot")
	if err := fs.Parse(args); err != nil {
		return err
	}
	t, err := readTree(*root)
	if err != nil {
		return err
	}
	var prev *trustdoc.Set
	if *previous != "" {
		if prev, err = c.previous(t, *previous, *key, false); err != nil {
			return err
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), checkTimeout)
	defer cancel()
	var client *github.Client
	if !*offline {
		client = c.github(c.env(tokenSecret))
	}
	var errs []error
	for _, a := range t.addons {
		if err := c.checkAddon(ctx, *root, a, lastOf(prev, a.ref), client); err != nil {
			errs = append(errs, err)
		}
	}
	if !slices.ContainsFunc(t.addons, func(a addon) bool { return a.ref == official.BotRef }) {
		fmt.Fprintf(c.out, "\n%s is not in the repository: its checks are left out.\n", official.BotRef)
	}
	return errors.Join(errs...)
}

// lastOf is the manifest of the newest version the last release has of ref, nil for none.
func lastOf(prev *trustdoc.Set, ref string) *manifest.Manifest {
	if prev == nil || !prev.Root.Lists(ref) {
		return nil
	}
	return prev.Manifests[prev.Addons[ref].Newest().ManifestSHA256]
}

func (c command) checkAddon(ctx context.Context, root string, a addon, last *manifest.Manifest, client *github.Client) error {
	m, err := a.trial()
	if err != nil {
		return fmt.Errorf("%s: %w", a.ref, err)
	}
	c.sayChanges(a, last, m)
	switch {
	case a.ref == official.BotRef:
		return c.checkBot(ctx, root, a, last, m, client)
	case path.Dir(a.dir) == paymentsDir:
		return refusal(a.ref, official.Adapter{ID: a.id, Template: a.template, Manifest: m, Previous: last}.Check())
	}
	return refusal(a.ref, []string{"the contract has no rules for it"})
}

func (c command) checkBot(ctx context.Context, root string, a addon, last, m *manifest.Manifest, client *github.Client) error {
	dockerfile, err := trustdoc.ReadFile(filepath.Join(root, filepath.FromSlash(a.imageOf().Dockerfile)), smallFileMax)
	if err != nil && !errors.Is(err, fs.ErrNotExist) { // without one the check of the imports fails
		return err
	}
	doc, err := json.Marshal(trustdoc.Addon{Ref: a.ref, AutoInstall: a.auto})
	if err != nil {
		return err
	}
	switch {
	case last != nil && last.Version == m.Version:
		// Its image is made. GitHub forgets the checks of a commit in time, and that must not hold
		// back the releases that come after.
		client = nil
		fmt.Fprintf(c.out, "\n%s %s is published: its commit is not asked about again.\n", a.ref, m.Version)
	case client == nil:
		fmt.Fprintf(c.out, "\nNobody has asked GitHub about the commit of %s.\n", a.ref)
	}
	return refusal(a.ref, official.Bot{Manifest: m, Doc: doc, Dockerfile: dockerfile, GitHub: client}.Check(ctx))
}

// sayChanges prints what a version asks for that the last one did not. One that is published has
// nothing to say.
func (c command) sayChanges(a addon, last, m *manifest.Manifest) {
	since := "new to the catalog"
	if last != nil {
		if last.Version == m.Version {
			return
		}
		since = "after " + last.Version
	}
	fmt.Fprintf(c.out, "\n#### %s %s, %s\n\n", a.ref, m.Version, since)
	changes := official.Changes(last, m)
	if len(changes) == 0 {
		fmt.Fprintln(c.out, "The same permissions and hosts.")
		return
	}
	for _, change := range changes {
		fmt.Fprintf(c.out, "    %s\n", change)
	}
}

// refusal is an error with every reason in a line of its own, nil without any.
func refusal(ref string, reasons []string) error {
	var errs []error
	for _, reason := range reasons {
		errs = append(errs, fmt.Errorf("%s: %s", ref, strings.Join(strings.Fields(reason), " ")))
	}
	return errors.Join(errs...)
}
