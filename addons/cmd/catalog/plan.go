package main

import (
	"cmp"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/getmikan/marketplace/addons/internal/trustdoc"
)

// renewBefore is how long before its end a root is signed anew though nothing in it changes.
const renewBefore = 60 * 24 * time.Hour

// plan is plan.json, what a release of v3 has to do.
type plan struct {
	// Published says that the last release has a catalog of v3: when no new one is due, its files go
	// into the next release as they are.
	Published bool `json:"published"`
	First     bool `json:"first"`
	Release   bool `json:"release"`
	// Reasons say why a release is due, for the summary of the run.
	Reasons []string `json:"reasons"`
	Build   []image  `json:"build"`
}

// image is an image to build: from addons/ as the context, by the Dockerfile there, with the id as
// the argument ADAPTER where the Dockerfile is shared.
type image struct {
	ID         string `json:"id"`
	Ref        string `json:"ref"`
	Version    string `json:"version"`
	Dir        string `json:"dir"`
	Dockerfile string `json:"dockerfile"`
	Image      string `json:"image"`
}

func (c command) plan(args []string) error {
	fs := flag.NewFlagSet("plan", flag.ContinueOnError)
	root, key := rootFlag(fs), keyFlag(fs)
	previous := fs.String("previous", "", "the directory with the files of the last release")
	base := fs.String("base", "", "the Git tag of the last release; not needed with -first")
	outFile := fs.String("out", "plan.json", "the plan")
	first := fs.Bool("first", false, "publish v3 for the first time")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *previous == "" || *base == "" && !*first {
		return errors.New("-previous is required, and -base without -first")
	}
	t, err := readTree(*root)
	if err != nil {
		return err
	}
	prev, err := c.previous(t, *previous, *key, *first)
	if err != nil {
		return err
	}
	p, err := c.makePlan(t, prev, *key, *first, func(commit string) ([]string, error) {
		return c.changed(*root, cmp.Or(commit, *base))
	})
	if err != nil {
		return err
	}
	body, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(*outFile, append(body, '\n'), 0o644); err != nil {
		return err
	}
	_, err = fmt.Fprintf(c.out, "%s\n", body)
	return err
}

// previous reads the last release of v3, nil when there is none. Nobody but the reviewer may bring
// back an old one, so it is held to the floor.
func (c command) previous(t tree, dir, key string, first bool) (*trustdoc.Set, error) {
	prev, err := c.lastSet(t.floor, dir, key)
	if prev == nil || err != nil {
		return nil, err
	}
	if first {
		return nil, errors.New("-first: the last release has a catalog of v3 already")
	}
	if err := t.floor.check(floor{Seq: prev.Root.Seq, SHA256: prev.RootSHA256}); err != nil {
		return nil, fmt.Errorf("the last release: %w", err)
	}
	return prev, nil
}

// lastSet reads the last release of v3, nil when there has been none.
func (c command) lastSet(f floor, dir, key string) (*trustdoc.Set, error) {
	pub, err := parseKey(key)
	if err != nil {
		return nil, err
	}
	files, err := trustdoc.ReadFiles(dir)
	if err != nil {
		return nil, err
	}
	if len(files) == 0 {
		if !f.empty() {
			return nil, fmt.Errorf("%s has no catalog of v3, and %s names root %d: the last release is not here whole", dir, floorFile, f.Seq)
		}
		return nil, nil
	}
	last, err := trustdoc.Catalog.OpenSet(files, pub, c.now())
	if err != nil {
		return nil, fmt.Errorf("the last release: %w", err)
	}
	return last, nil
}

// makePlan makes the plan. changed gives the files that differ since a commit, or since the last
// release for "".
func (c command) makePlan(t tree, prev *trustdoc.Set, key string, first bool, changed func(commit string) ([]string, error)) (plan, error) {
	p := plan{Published: prev != nil, First: first, Reasons: []string{}, Build: []image{}}
	if prev == nil && !first {
		return p, nil // nothing of v3 comes out before somebody asks for it
	}
	if err := t.checkReady(key); err != nil {
		return p, err
	}
	due, err := t.due(prev)
	if err != nil {
		return p, err
	}
	if prev != nil {
		if err := t.checkInputs(prev, due, changed); err != nil {
			return p, err
		}
	}
	added := map[string]trustdoc.Version{}
	for _, a := range due {
		p.Build = append(p.Build, a.imageOf())
		p.Reasons = append(p.Reasons, fmt.Sprintf("%s %s is new", a.ref, a.version))
		added[a.ref] = trustdoc.Version{Version: a.version}
	}
	other, err := t.otherChanges(prev, added, c.now())
	if err != nil {
		return p, err
	}
	p.Reasons = append(p.Reasons, other...)
	p.Release = len(p.Reasons) > 0 || first
	return p, nil
}

// otherChanges are the reasons for a release besides new versions. It drafts the release for that,
// so what the build would refuse is refused before an image is made.
func (t tree) otherChanges(prev *trustdoc.Set, added map[string]trustdoc.Version, now time.Time) ([]string, error) {
	publisher, err := t.publisher(prev, "", now)
	if err != nil {
		return nil, err
	}
	d, err := t.draft(prev, publisher, added)
	if err != nil {
		return nil, err
	}
	return changes(prev, d, now), nil
}

// due are the addons whose version the last release does not have.
func (t tree) due(prev *trustdoc.Set) ([]addon, error) {
	var due []addon
	for _, a := range t.addons {
		if prev == nil || !prev.Root.Lists(a.ref) {
			due = append(due, a)
			continue
		}
		newest := prev.Addons[a.ref].Newest()
		switch {
		case a.version == newest.Version:
			if err := a.checkSame(prev, newest); err != nil {
				return nil, err
			}
		case trustdoc.CompareVersions(a.version, newest.Version) <= 0:
			return nil, fmt.Errorf("%s: version %s is not newer than %s, which is published", a.ref, a.version, newest.Version)
		default:
			due = append(due, a)
		}
	}
	return due, nil
}

// checkSame holds the template of a published version to the manifest that was signed: with the
// values of that build it gives the same bytes, or the version has to grow.
func (a addon) checkSame(prev *trustdoc.Set, v trustdoc.Version) error {
	b := trustdoc.Build{Digest: v.Digest, Commit: a.commit, Key: prev.Manifests[v.ManifestSHA256].Publisher.Key}
	if b.Commit == "" && v.Source != nil {
		b.Commit = v.Source.Commit
	}
	body, _, err := trustdoc.Fill(a.template, b)
	if err != nil {
		return fmt.Errorf("%s: %w", a.ref, err)
	}
	if trustdoc.SHA256(body) != v.ManifestSHA256 {
		return fmt.Errorf("%s: %s or %s is another than version %s was published with: a change needs a new version",
			a.ref, trustdoc.ManifestFile, sourceFile, a.version)
	}
	return nil
}

// checkInputs refuses a change of what goes into an image that keeps its version. An adapter is
// compared with the commit it was built from: the catalog of protocol v2 is released though the
// plan of v3 has failed, so the last release may be newer than a change nobody has built. An addon
// of another repository names no commit of this one and is compared with the last release.
func (t tree) checkInputs(prev *trustdoc.Set, due []addon, changed func(commit string) ([]string, error)) error {
	for _, a := range t.addons {
		if slices.ContainsFunc(due, func(d addon) bool { return d.ref == a.ref }) {
			continue
		}
		var built string
		if source := prev.Addons[a.ref].Newest().Source; a.commit == "" && source != nil {
			built = source.Commit
		}
		paths, err := changed(built)
		if err != nil {
			return err
		}
		if i := slices.IndexFunc(paths, a.hasInput); i >= 0 {
			return fmt.Errorf("%s: %s has changed since version %s was published: raise the version", a.ref, paths[i], a.version)
		}
	}
	return nil
}

// hasInput says whether the image of a is made from the file name of addons/.
func (a addon) hasInput(name string) bool {
	switch {
	case strings.HasSuffix(name, ".md"), strings.HasSuffix(name, "_test.go"), slices.Contains(strings.Split(name, "/"), "testdata"):
		return false
	case strings.HasPrefix(name, a.dir+"/"):
		return true
	case path.Dir(a.dir) != paymentsDir, strings.HasPrefix(name, "internal/provider/providertest/"):
		return false
	}
	// TestInputs holds the adapters to these: they import nothing else of the module.
	return name == "go.mod" || name == "go.sum" || name == ".dockerignore" ||
		strings.HasPrefix(name, paymentsDir+"/Dockerfile") || strings.HasPrefix(name, "internal/provider/")
}

func (a addon) imageOf() image {
	dockerfile := path.Join(a.dir, "Dockerfile")
	if path.Dir(a.dir) == paymentsDir {
		dockerfile = paymentsDir + "/Dockerfile"
	}
	return image{ID: a.id, Ref: a.ref, Version: a.version, Dir: a.dir, Dockerfile: dockerfile, Image: a.image}
}

// gitChanged lists the files under root that differ between base and HEAD, by their paths from
// root. A base that is no ancestor of HEAD would tell of the changes of another branch.
func gitChanged(root, base string) ([]string, error) {
	commit, err := git(root, "rev-parse", "--verify", "--end-of-options", base+"^{commit}")
	if err != nil {
		return nil, fmt.Errorf("-base %q: %w", base, err)
	}
	commit = strings.TrimSpace(commit)
	if _, err := git(root, "merge-base", "--is-ancestor", commit, "HEAD"); err != nil {
		return nil, fmt.Errorf("-base %q is not an ancestor of HEAD: %w", base, err)
	}
	// Without --no-renames a file moved out of the inputs would show by its new name alone.
	out, err := git(root, "diff", "--relative", "--no-renames", "--name-only", "-z", commit, "HEAD")
	if err != nil {
		return nil, err
	}
	return strings.FieldsFunc(out, func(r rune) bool { return r == 0 }), nil
}

func git(dir string, args ...string) (string, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	cmd := exec.Command("git", args...)
	cmd.Dir = abs
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("git %s: %w: %s", args[0], err, strings.TrimSpace(stderr.String()))
	}
	return string(out), nil
}
