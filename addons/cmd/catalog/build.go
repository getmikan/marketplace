package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"regexp"
	"slices"
	"time"

	"github.com/getmikan/marketplace/addons/internal/official"
	"github.com/getmikan/marketplace/addons/internal/trustdoc"
)

// digests is the repeatable -digest id=sha256:… flag.
type digests map[string]string

var formDigest = regexp.MustCompile(`^([a-z][a-z0-9-]{1,31})=(sha256:[0-9a-f]{64})$`)

func (d digests) String() string { return fmt.Sprint(map[string]string(d)) }

func (d digests) Set(v string) error {
	m := formDigest.FindStringSubmatch(v)
	if m == nil || m[2] == trustdoc.ZeroDigest {
		return fmt.Errorf("%q: want id=sha256:… of an image", v)
	}
	if _, twice := d[m[1]]; twice {
		return fmt.Errorf("two digests for %s", m[1])
	}
	d[m[1]] = m[2]
	return nil
}

func (c command) build(args []string) error {
	fs := flag.NewFlagSet("build", flag.ContinueOnError)
	root, key := rootFlag(fs), keyFlag(fs)
	planFile := fs.String("plan", "", "plan.json of this very commit")
	previous := fs.String("previous", "", "the directory with the files of the last release")
	commit := fs.String("commit", "", "the commit the adapters were built from")
	out := fs.String("out", "dist", "the directory of the release")
	ds := digests{}
	fs.Var(ds, "digest", "id=sha256:… of an image the plan had built (one for each)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *planFile == "" || *previous == "" || !isCommit(*commit) {
		return errors.New("-plan, -previous and -commit, the 40 hex digits of a commit, are required")
	}
	s, err := c.signers(*key)
	if err != nil {
		return err
	}
	t, err := readTree(*root)
	if err != nil {
		return err
	}
	var p plan
	if err := readJSON(*planFile, &p); err != nil {
		return err
	}
	files, made, err := c.makeRelease(t, p, *previous, s, ds, *commit)
	if err != nil {
		return err
	}
	if err := files.Write(*out); err != nil {
		return err
	}
	return json.NewEncoder(c.out).Encode(made)
}

// makeRelease makes the files of the release the plan asks for and gives its root, as
// root-floor.v3.json names it. The plan came as an artifact of a job that holds no key, so what it
// says is worked out here again.
func (c command) makeRelease(t tree, p plan, previous string, s signers, ds digests, commit string) (trustdoc.Files, floor, error) {
	if !p.Release {
		return nil, floor{}, errors.New("the plan has no release of v3: the files of the last one go on as they are")
	}
	if err := t.checkReady(s.catalogText(), s.publisherText()); err != nil {
		return nil, floor{}, err
	}
	prev, err := c.previous(t, previous, s.catalogText(), p.First)
	if err != nil {
		return nil, floor{}, err
	}
	if prev == nil && !p.First {
		return nil, floor{}, errors.New("the last release has no catalog of v3, and the plan is not of the first one")
	}
	due, err := t.due(prev)
	if err != nil {
		return nil, floor{}, err
	}
	if err := checkPlanned(due, p, ds); err != nil {
		return nil, floor{}, err
	}
	d, err := t.signedDraft(prev, due, s, ds, commit, c.now())
	if err != nil {
		return nil, floor{}, err
	}
	root := floor{Seq: 1}
	if prev != nil {
		root.Seq = prev.Root.Seq + 1
	}
	files, err := trustdoc.Catalog.Publish(d, root.Seq, s.catalog, c.now())
	if err != nil {
		return nil, floor{}, err
	}
	if doc, ok := files[trustdoc.AddonFile(official.BotRef)]; ok {
		if reasons := official.CheckAutoInstall(doc); len(reasons) > 0 {
			return nil, floor{}, refusal(official.BotRef, reasons)
		}
	}
	root.SHA256 = trustdoc.SHA256(files[trustdoc.RootFile])
	return files, root, nil
}

// signedDraft is the next release with the manifests of all its versions: those of the due addons
// are signed now, the others go on as they were published.
func (t tree) signedDraft(prev *trustdoc.Set, due []addon, s signers, ds digests, commit string, now time.Time) (trustdoc.Draft, error) {
	publisher, err := t.publisher(prev, s.publisherText(), now)
	if err != nil {
		return trustdoc.Draft{}, err
	}
	added := map[string]trustdoc.Version{}
	manifests := map[string]trustdoc.Signed{} // by sha256
	for _, a := range due {
		signed, v, err := a.sign(s, ds[a.id], commit, trustdoc.Time(now))
		if err != nil {
			return trustdoc.Draft{}, fmt.Errorf("%s: %w", a.ref, err)
		}
		added[a.ref], manifests[v.ManifestSHA256] = v, signed
	}
	d, err := t.draft(prev, publisher, added)
	if err != nil {
		return d, err
	}
	for _, doc := range d.Addons {
		for _, v := range doc.Versions {
			signed, isNew := manifests[v.ManifestSHA256]
			if !isNew {
				signed = prev.Signed(v)
			}
			d.Put(signed)
		}
	}
	return d, nil
}

// checkPlanned wants the plan to have the images the tree needs, and a digest for each of them and
// for no other.
func checkPlanned(due []addon, p plan, ds digests) error {
	images := []image{}
	for _, a := range due {
		images = append(images, a.imageOf())
		if ds[a.id] == "" {
			return fmt.Errorf("no digest of the image of %s %s", a.ref, a.version)
		}
	}
	if !slices.Equal(images, p.Build) {
		return errors.New("the plan is of another commit: it has other images to build")
	}
	if len(ds) != len(due) {
		return errors.New("a digest is given for an image the plan does not have")
	}
	return nil
}

// sign makes the manifest of the version of a from its template.
func (a addon) sign(s signers, digest, commit, at string) (trustdoc.Signed, trustdoc.Version, error) {
	if a.commit != "" {
		commit = a.commit
	}
	body, m, err := trustdoc.Fill(a.template, trustdoc.Build{Digest: digest, Commit: commit, Key: s.publisherText()})
	if err != nil {
		return trustdoc.Signed{}, trustdoc.Version{}, err
	}
	signed, err := trustdoc.SignManifest(body, s.publisher)
	if err != nil {
		return trustdoc.Signed{}, trustdoc.Version{}, err
	}
	return signed, trustdoc.NewVersion(signed, m, at), nil
}
