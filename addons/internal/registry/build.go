package registry

import (
	"crypto/ed25519"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"

	"github.com/getmikan/marketplace/addons/internal/trustdoc"
)

// Publish makes the release of the registry, with the root of the number seq that key signs.
// Everything goes through the rules once more, from the signature of each manifest on.
func (t *Tree) Publish(seq int64, key ed25519.PrivateKey, now time.Time) (trustdoc.Files, error) {
	d, err := t.draft()
	if err != nil {
		return nil, err
	}
	return trustdoc.Registry.Publish(d, seq, key, now)
}

// Check says whether a release can be made of the registry. No server sees the key it signs with.
func (t *Tree) Check(now time.Time) error {
	_, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		return err
	}
	_, err = t.Publish(1, key, now)
	return err
}

// CheckGone refuses a registry an addon of the last release is gone from without a word: every server
// that runs it would stop it.
func (t *Tree) CheckGone(last trustdoc.Root) error {
	for _, e := range last.Addons {
		if _, stays := t.listings[e.Ref]; !stays && !t.revoked.Revokes(e.Ref) {
			return fmt.Errorf("%s is published and not in %s any more: servers would stop it, so say why in refs of %s or bring it back", e.Ref, addonsDir, revokedPath)
		}
	}
	return nil
}

// CheckKept refuses an addon that is another one than last, its doc of the last release: in a namespace of
// another account, or with other bytes for a version servers have. No release of an author gets that far,
// so somebody put it into Git by hand.
func (t *Tree) CheckKept(last trustdoc.Addon) error {
	l, listed := t.listings[last.Ref]
	if !listed || t.revoked.Revokes(last.Ref) {
		return nil // CheckGone
	}
	if l.OwnerID != last.OwnerID {
		return fmt.Errorf("%s is published for the account %d of GitHub, not for %d: a namespace has one owner", last.Ref, last.OwnerID, l.OwnerID)
	}
	for _, v := range last.Versions {
		if now, stays := l.version(v.Version); stays && now.ManifestSHA256 != v.ManifestSHA256 {
			return fmt.Errorf("version %s of %s is published with other bytes: a change needs a new version", v.Version, last.Ref)
		}
	}
	return nil
}

// draft is the release before its hashes. A revoked addon is not in it, whether its files are still in
// Git or not.
func (t *Tree) draft() (trustdoc.Draft, error) {
	d := trustdoc.Draft{RevokedKeys: t.revoked.Keys, RevokedRefs: t.revoked.Refs, Publishers: t.publishers}
	listed := map[string]bool{revokedPath: true}
	for _, ref := range slices.Sorted(maps.Keys(t.listings)) {
		l := t.listings[ref]
		for _, v := range l.Versions {
			listed[manifestPath(v.ManifestSHA256)] = true
		}
		if t.revoked.Revokes(ref) {
			continue
		}
		if err := t.checkListing(l, &d); err != nil {
			return d, fmt.Errorf("%s: %w", ref, err)
		}
		d.Addons = append(d.Addons, trustdoc.Addon{Ref: ref, Versions: l.Versions, MinSafe: t.revoked.MinSafe[ref], Revoked: t.revoked.Of(ref),
			Repo: l.Repo, RepoID: l.RepoID, OwnerID: l.OwnerID})
	}
	if err := t.checkOrphans(listed); err != nil {
		return d, err
	}
	return d, t.checkRevocations()
}

// checkListing holds an addon to the rules and puts its manifests into d. Their signatures and that
// they are of the addon, are read back from the release.
func (t *Tree) checkListing(l Listing, d *trustdoc.Draft) error {
	p, ok := t.publishers[trustdoc.Namespace(l.Ref)]
	switch {
	case !ok:
		return fmt.Errorf("there is no %s", publisherPath(trustdoc.Namespace(l.Ref)))
	case p.OwnerID != l.OwnerID:
		return fmt.Errorf("its owner is %d, that of the namespace %d", l.OwnerID, p.OwnerID)
	}
	for _, v := range l.Versions {
		signed, err := t.signed(v.ManifestSHA256)
		if err != nil {
			return err
		}
		m, err := manifest.Parse(signed.Body)
		if err == nil {
			err = checkManifest(m)
		}
		if err != nil {
			return fmt.Errorf("the manifest of %s: %w", v.Version, err)
		}
		d.Put(signed)
	}
	return nil
}

// checkOrphans refuses a manifest no addon has. listed are the manifests the addons do.
func (t *Tree) checkOrphans(listed map[string]bool) error {
	for _, name := range slices.Sorted(maps.Keys(t.files)) {
		if strings.HasPrefix(name, manifestsDir) && formManifestPath.MatchString(name) && !listed[strings.TrimSuffix(name, trustdoc.SigSuffix)] {
			return fmt.Errorf("%s: no addon has it", name)
		}
	}
	return nil
}

// checkRevocations refuses to revoke a version of an addon the registry does not have: it has no doc
// to say so in, and nobody would hear of it.
func (t *Tree) checkRevocations() error {
	refs := slices.Collect(maps.Keys(t.revoked.MinSafe))
	for _, v := range t.revoked.Versions {
		refs = append(refs, v.Ref)
	}
	slices.Sort(refs)
	for _, ref := range refs {
		if _, ok := t.listings[ref]; !ok && !t.revoked.Revokes(ref) {
			return fmt.Errorf("%s: the registry has no %s to revoke a version of: refs takes back an addon from anywhere", revokedPath, ref)
		}
	}
	return nil
}

// Unlisted are the revoked versions the registry does not have, for a maintainer to see a slip of the
// pen: they may as well be ones that dropped out, or one that must not get in.
func (t *Tree) Unlisted() []string {
	var unlisted []string
	for _, v := range t.revoked.Versions {
		if l, ok := t.listings[v.Ref]; ok {
			if _, listed := l.version(v.Version); !listed {
				unlisted = append(unlisted, v.Ref+" "+v.Version)
			}
		}
	}
	return unlisted
}

// SameContent says whether two roots list the same: only their numbers and terms may differ. The docs
// are named by their sha256, so what the roots say is all there is to compare.
func SameContent(a, b trustdoc.Root) bool {
	a.Seq, a.Expires = b.Seq, b.Expires
	return reflect.DeepEqual(a, b)
}
