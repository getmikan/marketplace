package trustdoc

import (
	"cmp"
	"crypto/ed25519"
	"fmt"
	"slices"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"
)

// Draft is a release before anything of it is hashed or signed.
type Draft struct {
	// TimestampKeys are the catalog's alone.
	TimestampKeys []string
	RevokedKeys   []RevokedKey
	RevokedRefs   []RevokedRef
	// Addons are the docs, whose Publisher Publish fills in from Publishers, by the namespace.
	Addons     []Addon
	Publishers map[string]Publisher
	// Manifests are the manifests of all the versions with their signatures (Put).
	Manifests Files
}

// Put adds the manifest of a version.
func (d *Draft) Put(s Signed) {
	if d.Manifests == nil {
		d.Manifests = Files{}
	}
	d.Manifests.put(VersionFile(SHA256(s.Body)), s)
}

// Publish makes the files of a release: the docs, the root over them, which key signs and which
// holds for as long as the origin lets it from now, and the manifests. One Draft gives the same
// files at the same now. What it gives has been read back as a server reads it.
func (o Origin) Publish(d Draft, seq int64, key ed25519.PrivateKey, now time.Time) (Files, error) {
	files := Files{}
	for name, body := range d.Manifests {
		files[name] = body
	}
	refs, err := d.putPublishers(files)
	if err != nil {
		return nil, err
	}
	root := Root{Format: format, Seq: seq, Expires: Time(now.Add(o.term)), TimestampKeys: d.TimestampKeys, Addons: []Entry{},
		RevokedKeys: d.RevokedKeys, RevokedRefs: d.RevokedRefs}
	for _, a := range d.Addons {
		a.Format, a.Publisher = format, refs[Namespace(a.Ref)]
		entry, err := o.entry(files, a)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", a.Ref, err)
		}
		root.Addons = append(root.Addons, entry)
	}
	slices.SortFunc(root.Addons, func(a, b Entry) int { return cmp.Compare(a.Ref, b.Ref) })
	signed, err := o.signRoot(root, key)
	if err != nil {
		return nil, err
	}
	files.put(RootFile, signed)
	if err := files.checkCount(); err != nil {
		return nil, err
	}
	set, err := o.OpenSet(files, PublicOf(key), now)
	if err != nil {
		return nil, fmt.Errorf("the release does not read back: %w", err)
	}
	return files, set.CheckOnly(files)
}

// putPublishers puts the docs of the publishers that have an addon into files, and gives what the
// docs of their addons say of each.
func (d Draft) putPublishers(files Files) (map[string]PublisherRef, error) {
	refs := map[string]PublisherRef{}
	for _, a := range d.Addons {
		ns := Namespace(a.Ref)
		p, ok := d.Publishers[ns]
		if !ok {
			return nil, fmt.Errorf("%s: its publisher is not known", a.Ref)
		}
		if _, met := refs[ns]; met {
			continue
		}
		ref := PublisherRef{NS: ns, Key: p.Key}
		if p.needsDoc() {
			body, err := encode(p)
			if err != nil {
				return nil, err
			}
			ref.Doc, ref.DocSHA256 = PublisherFile(ns), SHA256(body)
			files[ref.Doc] = body
		}
		refs[ns] = ref
	}
	return refs, nil
}

// entry puts the doc of a into files and gives its entry of the root.
func (o Origin) entry(files Files, a Addon) (Entry, error) {
	if len(a.Versions) == 0 {
		return Entry{}, fmt.Errorf("it has no version")
	}
	newest := a.Newest()
	m, err := manifest.Parse(files[VersionFile(newest.ManifestSHA256)])
	if err != nil {
		return Entry{}, fmt.Errorf("the manifest of %s: %w", newest.Version, err)
	}
	body, err := encode(a)
	if err != nil {
		return Entry{}, err
	}
	e := Entry{Ref: a.Ref, Tier: o.tier, Doc: AddonFile(a.Ref), DocSHA256: SHA256(body),
		Summary: Summary{Name: m.Name, Description: m.Description, Version: newest.Version}}
	if o.catalog {
		_, e.IID = splitRef(a.Ref)
	}
	files[e.Doc] = body
	return e, nil
}
