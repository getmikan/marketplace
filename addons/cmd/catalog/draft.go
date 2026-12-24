package main

import (
	"fmt"
	"reflect"
	"slices"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addontrust"

	"github.com/getmikan/marketplace/addons/internal/trustdoc"
)

// keepVersions is how many versions of an addon the catalog has. Each is two files of a release,
// and there is no going back to one that is gone from it.
const keepVersions = 10

// publisher is getmikan as the next release has him, signer his key in the environment, "" for a
// plan, which has none.
func (t tree) publisher(prev *trustdoc.Set, signer string, now time.Time) (trustdoc.Publisher, error) {
	var p trustdoc.Publisher
	if prev != nil {
		p = prev.Publishers[trustdoc.OfficialNS]
	}
	p, err := t.rotated(p, now)
	if err != nil {
		return p, err
	}
	switch {
	case p.Key == "" && signer == "":
		return p, nil
	case p.Key == "":
		p = trustdoc.NewPublisher(trustdoc.OfficialNS, signer)
	case signer != "" && signer != p.Key:
		return p, fmt.Errorf("%s is %s, the published addons are signed by %s: a new key comes with a rotation the old one signed (mikan-addon rotate)",
			publisherSecret, fingerprint(signer), fingerprint(p.Key))
	}
	if t.revoked.RevokesKey(p.Key) {
		return p, fmt.Errorf("%s revokes the key the addons of the catalog are signed with: every one of them would stop", revokedFile)
	}
	return p, nil
}

// rotated is p with the rotation of the repository, if the last release has not taken it yet.
func (t tree) rotated(p trustdoc.Publisher, now time.Time) (trustdoc.Publisher, error) {
	if t.rotation == nil {
		return p, nil
	}
	if p.Key == "" {
		return p, fmt.Errorf("%s: there is no published key to change", trustdoc.RotateFile)
	}
	d, err := trustdoc.ReadRotation(t.rotation.Body, now)
	if err != nil || d.NewKey == p.Key {
		return p, err
	}
	return p.Rotate(*t.rotation, now)
}

// draft is the release after prev, with the versions added by ref and with what the files of the
// repository say now. The manifests are the build's to put in.
func (t tree) draft(prev *trustdoc.Set, publisher trustdoc.Publisher, added map[string]trustdoc.Version) (trustdoc.Draft, error) {
	d := trustdoc.Draft{TimestampKeys: t.freshness, RevokedKeys: t.revoked.Keys, RevokedRefs: t.revoked.Refs,
		Publishers: map[string]trustdoc.Publisher{trustdoc.OfficialNS: publisher}}
	if err := t.checkKnown(prev); err != nil {
		return d, err
	}
	for _, a := range t.addons {
		doc := trustdoc.Addon{Ref: a.ref, MinSafe: t.revoked.MinSafe[a.ref], Revoked: t.revoked.Of(a.ref), AutoInstall: a.auto}
		if prev != nil {
			doc.Versions = slices.Clone(prev.Addons[a.ref].Versions)
		}
		if v, ok := added[a.ref]; ok {
			doc.Versions = append(doc.Versions, v)
		}
		if err := checkRevocations(doc); err != nil {
			return d, fmt.Errorf("%s: %s: %w", revokedFile, a.ref, err)
		}
		if err := t.checkSigner(prev, doc.Newest()); err != nil {
			return d, fmt.Errorf("%s: %w", a.ref, err)
		}
		doc.Trim(keepVersions)
		d.Addons = append(d.Addons, doc)
	}
	return d, nil
}

// checkKnown refuses an addon that is gone from the repository without a word: every server that
// runs it would stop it. It refuses as well a revocation of something the catalog does not have,
// which would revoke nothing.
func (t tree) checkKnown(prev *trustdoc.Set) error {
	has := func(ref string) bool {
		return t.revoked.Revokes(ref) || slices.ContainsFunc(t.addons, func(a addon) bool { return a.ref == ref })
	}
	if prev != nil {
		for _, e := range prev.Root.Addons {
			if !has(e.Ref) {
				return fmt.Errorf("%s is published and not in the repository: servers would stop it, so say why in refs of %s or bring it back", e.Ref, revokedFile)
			}
		}
	}
	for _, r := range t.revoked.Refs {
		// One of an author is for what the registry gave out, and nothing here knows it.
		if trustdoc.Namespace(r.Ref) == trustdoc.OfficialNS && !t.everHad(prev, r.Ref) {
			return fmt.Errorf("%s: refs: the catalog has never had %s", revokedFile, r.Ref)
		}
	}
	for _, v := range t.revoked.Versions {
		if !has(v.Ref) {
			return fmt.Errorf("%s: versions: the catalog has no %s", revokedFile, v.Ref)
		}
	}
	for ref := range t.revoked.MinSafe {
		if !has(ref) {
			return fmt.Errorf("%s: min_safe: the catalog has no %s", revokedFile, ref)
		}
	}
	return nil
}

// everHad says whether an addon revoked whole is one of the catalog's: its directory is still here,
// or the last release has it, as an addon or as one taken back.
func (t tree) everHad(prev *trustdoc.Set, ref string) bool {
	if slices.Contains(t.withdrawn, ref) {
		return true
	}
	return prev != nil && (prev.Root.Lists(ref) ||
		slices.ContainsFunc(prev.Root.RevokedRefs, func(r trustdoc.RevokedRef) bool { return r.Ref == ref }))
}

// checkSigner refuses to revoke a key the publisher has left while it is the one that signed the
// newest version of an addon: servers would stop the addon and find none to go over to. What the
// build is yet to sign is not in prev.
func (t tree) checkSigner(prev *trustdoc.Set, newest trustdoc.Version) error {
	if prev == nil {
		return nil
	}
	m, published := prev.Manifests[newest.ManifestSHA256]
	if published && t.revoked.RevokesKey(m.Publisher.Key) {
		return fmt.Errorf("%s revokes the key that signed %s, the newest version, and servers would stop it: raise the version in the same change", revokedFile, newest.Version)
	}
	return nil
}

// checkRevocations holds what is revoked of an addon to its versions, before the oldest are
// dropped.
func checkRevocations(doc trustdoc.Addon) error {
	newest := doc.Newest().Version
	if doc.MinSafe != "" && trustdoc.CompareVersions(doc.MinSafe, newest) > 0 {
		return fmt.Errorf("min_safe %s is above %s, the newest version: nobody could run any", doc.MinSafe, newest)
	}
	// With fewer versions than are kept, each that ever came out is still here.
	whole := len(doc.Versions) < keepVersions
	for _, r := range doc.Revoked {
		listed := slices.ContainsFunc(doc.Versions, func(v trustdoc.Version) bool { return v.Version == r.Version })
		if !listed && (whole || trustdoc.CompareVersions(r.Version, newest) > 0) {
			return fmt.Errorf("version %s has never been published (for those from before the addon was revoked whole there is min_safe)", r.Version)
		}
	}
	return nil
}

// changes says what the draft has other than the last release, besides new versions, and whether
// the root is about to end.
func changes(prev *trustdoc.Set, d trustdoc.Draft, now time.Time) []string {
	if prev == nil {
		return nil
	}
	var reasons []string
	add := func(changed bool, format string, args ...any) {
		if changed {
			reasons = append(reasons, fmt.Sprintf(format, args...))
		}
	}
	for _, doc := range d.Addons {
		last, known := prev.Addons[doc.Ref]
		last.Publisher, last.Format = doc.Publisher, doc.Format
		last.Versions = doc.Versions // a new one is a reason of its own
		add(known && !reflect.DeepEqual(last, doc), "what is revoked of %s or its auto_install has changed", doc.Ref)
	}
	for _, e := range prev.Root.Addons {
		add(!slices.ContainsFunc(d.Addons, func(a trustdoc.Addon) bool { return a.Ref == e.Ref }), "%s is revoked", e.Ref)
	}
	add(!slices.Equal(prev.Root.RevokedRefs, d.RevokedRefs), "revoked_refs have changed")
	add(!slices.Equal(prev.Root.RevokedKeys, d.RevokedKeys), "revoked_keys have changed")
	add(!slices.Equal(prev.Root.TimestampKeys, d.TimestampKeys), "the keys of the freshness have changed")
	last, known := prev.Publishers[trustdoc.OfficialNS]
	add(known && last.Key != d.Publishers[trustdoc.OfficialNS].Key, "the key of %s changes", trustdoc.OfficialNS)
	add(prev.Root.Until(now) < renewBefore, "the root ends at %s", prev.Root.Expires)
	return reasons
}

// fingerprint is the fingerprint of a key in the form of the documents.
func fingerprint(key string) string {
	pub, err := addontrust.ParsePublisherKey(key)
	if err != nil {
		return "no key"
	}
	return addontrust.Fingerprint(pub)
}
