package trustdoc

import (
	"crypto/ed25519"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"
)

// Set is a release the whole chain of which holds, but for the freshness of the catalog.
type Set struct {
	Root       Root
	RootSHA256 string
	// Addons are the docs by ref, and Publishers all their publishers by namespace.
	Addons     map[string]Addon
	Publishers map[string]Publisher
	// Manifests are the manifests by their sha256.
	Manifests map[string]*manifest.Manifest

	files Files // those of the chain
}

// OpenSet reads a release from files as a server does, from the root the key signed down to the
// manifest of every version. A release past its end is read as well (Root.CheckCurrent).
func (o Origin) OpenSet(files Files, key ed25519.PublicKey, now time.Time) (*Set, error) {
	root, err := files.Signed(RootFile)
	if err != nil {
		return nil, err
	}
	s := &Set{RootSHA256: SHA256(root.Body), Addons: map[string]Addon{}, Publishers: map[string]Publisher{},
		Manifests: map[string]*manifest.Manifest{}, files: Files{}}
	s.files.put(RootFile, root)
	if s.Root, err = o.OpenRoot(root, key, now); err != nil {
		return nil, err
	}
	for _, e := range s.Root.Addons {
		if err := s.addAddon(o, files, e, now); err != nil {
			return nil, fmt.Errorf("%s: %w", e.Ref, err)
		}
	}
	return s, nil
}

func (s *Set) addAddon(o Origin, files Files, e Entry, now time.Time) error {
	body, err := s.take(files, e.Doc)
	if err != nil {
		return err
	}
	a, err := o.OpenAddon(e, body)
	if err != nil {
		return err
	}
	if err := s.addPublisher(o, files, a.Publisher, now); err != nil {
		return err
	}
	for _, v := range a.Versions {
		if err := s.addVersion(o, files, a, v); err != nil {
			return fmt.Errorf("version %s: %w", v.Version, err)
		}
	}
	if newest := a.Newest().Version; e.Summary.Version != newest {
		return fmt.Errorf("the root has %s for the newest version, the doc %s", e.Summary.Version, newest)
	}
	s.Addons[e.Ref] = a
	return nil
}

// addPublisher reads the publisher ref names. All the addons of a namespace have one publisher.
func (s *Set) addPublisher(o Origin, files Files, ref PublisherRef, now time.Time) error {
	p := NewPublisher(ref.NS, ref.Key)
	if ref.Doc != "" {
		body, err := s.take(files, ref.Doc)
		if err != nil {
			return err
		}
		if p, err = o.openPublisher(ref, body, now); err != nil {
			return err
		}
	} else if !o.catalog {
		return fmt.Errorf("the registry has no %s to say whose the namespace is", PublisherFile(ref.NS))
	}
	if known, met := s.Publishers[ref.NS]; met && (known.Key != p.Key || known.needsDoc() != p.needsDoc()) {
		return fmt.Errorf("another addon of %s has another publisher", ref.NS)
	}
	s.Publishers[ref.NS] = p
	return nil
}

func (s *Set) addVersion(o Origin, files Files, a Addon, v Version) error {
	name := VersionFile(v.ManifestSHA256)
	signed, err := files.Signed(name)
	if err != nil {
		return err
	}
	if sum := SHA256(signed.Body); sum != v.ManifestSHA256 {
		return fmt.Errorf("%s: sha256 %s", name, sum)
	}
	if strings.TrimRight(string(signed.Sig), " \t\r\n") != v.ManifestSig {
		return fmt.Errorf("%s%s: not the signature of the addon's doc", name, SigSuffix)
	}
	m, key, err := OpenManifest(signed)
	if err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	if err := s.Publishers[a.Publisher.NS].signs(key); err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	if err := o.checkListed(m, a.Ref, v); err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	s.files.put(name, signed)
	s.Manifests[v.ManifestSHA256] = m
	return nil
}

// checkListed holds a manifest to the line of the doc that lists it.
func (o Origin) checkListed(m *manifest.Manifest, ref string, v Version) error {
	switch {
	case m.Ref != ref:
		return fmt.Errorf("it is of %s", m.Ref)
	case m.Version != v.Version:
		return fmt.Errorf("it is of version %s", m.Version)
	case m.Runtime.Type == manifest.RuntimeExternal:
		return fmt.Errorf("a process of the admin's own is not listed anywhere")
	case digestOf(m) != v.Digest:
		return fmt.Errorf("it is of another digest than the doc has")
	case v.Source != nil && (m.Source == nil || *v.Source != Source{Repo: m.Source.Repo, Commit: m.Source.Commit}):
		return fmt.Errorf("it is of another source than the doc has")
	case m.Contributes.Payment != nil && !o.catalog:
		return fmt.Errorf("payment providers come from the catalog alone")
	}
	return nil
}

// take is the file name of files, which now belongs to the chain.
func (s *Set) take(files Files, name string) ([]byte, error) {
	body, ok := files[name]
	if !ok {
		return nil, fmt.Errorf("%s is missing", name)
	}
	s.files[name] = body
	return body, nil
}

// CheckOnly refuses files with one the chain does not lead to, but for the freshness: it was meant
// for another release, or for this one and is not in it.
func (s *Set) CheckOnly(files Files) error {
	for _, name := range slices.Sorted(maps.Keys(files)) {
		if _, ok := s.files[name]; !ok && strings.TrimSuffix(name, SigSuffix) != TimestampFile {
			return fmt.Errorf("%s: nothing in the release leads to it", name)
		}
	}
	return nil
}

// Files are the files of the chain: all of the release but the freshness, and nothing that only lay
// next to them.
func (s *Set) Files() Files { return maps.Clone(s.files) }

// Signed is the signed manifest of a version of the set.
func (s *Set) Signed(v Version) Signed {
	name := VersionFile(v.ManifestSHA256)
	return Signed{Body: s.files[name], Sig: s.files[name+SigSuffix]}
}

// OpenTimestamp reads the freshness of the catalog's release from files.
func (s *Set) OpenTimestamp(files Files, now time.Time) (Timestamp, error) {
	signed, err := files.Signed(TimestampFile)
	if err != nil {
		return Timestamp{}, err
	}
	return OpenTimestamp(s.Root, s.RootSHA256, signed, now)
}
