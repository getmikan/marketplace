package registry

import (
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addontrust"

	"github.com/getmikan/marketplace/addons/internal/trustdoc"
)

// checkOwner holds the namespace of a release to the account its repository belongs to. A name of
// GitHub goes to whoever takes it once it is free, so what counts for a namespace the registry has is
// the number of the account, under whatever name that is now.
func (t *Tree) checkOwner(src *Source) error {
	ns, owner := trustdoc.Namespace(src.Manifest.Ref), src.Repo.Owner
	p, known := t.publishers[ns]
	switch {
	case owner.ID <= 0:
		return errors.New("GitHub does not say whose the repository is")
	case known && p.OwnerID != owner.ID:
		return fmt.Errorf("the namespace %s belongs to another account of GitHub: its number is %d, that of the repository's owner %d", ns, p.OwnerID, owner.ID)
	case !known && ns != strings.ToLower(owner.Login):
		return fmt.Errorf("the namespace %s is not the owner of the repository, %s", ns, strings.ToLower(owner.Login))
	}
	return nil
}

// signer is the publisher of a new version as the release has him, and why a person must look at him,
// "" for one the registry knows by this key or by a rotation to it. fresh says that his chain of keys
// begins anew: nothing the registry has of him is signed by it.
func (t *Tree) signer(src *Source, now time.Time) (p trustdoc.Publisher, why string, fresh bool, err error) {
	ns := trustdoc.Namespace(src.Manifest.Ref)
	if t.revoked.RevokesKey(src.Key) {
		return p, "", false, fmt.Errorf("it is signed by %s, a revoked key", fingerprint(src.Key))
	}
	known, ok := t.publishers[ns]
	if ok && known.Key == src.Key {
		return known, "", false, nil // a rotation in the release is the one that led here
	}
	p = trustdoc.NewPublisher(ns, src.Key)
	p.OwnerID = src.Repo.Owner.ID
	if !ok {
		return p, fmt.Sprintf("the publisher %s is new to the registry, with the key %s", ns, fingerprint(src.Key)), true, nil
	}
	if left(known, src.Key) {
		return p, "", false, fmt.Errorf("it is signed by %s, a key the publisher has left for %s", fingerprint(src.Key), fingerprint(known.Key))
	}
	rotated, err := t.rotate(known, src, now)
	if err != nil {
		return p, fmt.Sprintf("the key of %s is now %s, it was %s: %v", ns, fingerprint(src.Key), fingerprint(known.Key), err), true, nil
	}
	return rotated, "", false, nil
}

// rotate is p with the rotation of the release, which must lead from his key now to the one that
// signed the manifest. Whoever has a revoked key can sign one as well, so none counts from there.
func (t *Tree) rotate(p trustdoc.Publisher, src *Source, now time.Time) (trustdoc.Publisher, error) {
	if t.revoked.RevokesKey(p.Key) {
		return p, errors.New("the old key is revoked, so no rotation from it counts")
	}
	if src.Rotation == nil {
		return p, errors.New("the change comes without a rotation the old key signed")
	}
	next, err := p.Rotate(*src.Rotation, now)
	if err != nil {
		return p, fmt.Errorf("the rotation of the release does not lead there: %w", err)
	}
	if next.Key != src.Key {
		return p, fmt.Errorf("the rotation of the release does not lead there, but to %s", fingerprint(next.Key))
	}
	return next, nil
}

// left says whether p had the key before he rotated from it.
func left(p trustdoc.Publisher, key string) bool {
	for _, r := range p.Rotations {
		var d trustdoc.RotateDoc
		body, err := base64.StdEncoding.DecodeString(r.Doc)
		if err != nil || addontrust.DecodeStrict(body, len(body), &d) != nil {
			continue // Check refuses such a chain
		}
		if d.OldFP == fingerprint(key) {
			return true
		}
	}
	return false
}

// fingerprint is that of a key in the form of the documents.
func fingerprint(key string) string {
	pub, err := addontrust.ParsePublisherKey(key)
	if err != nil {
		return "no key"
	}
	return addontrust.Fingerprint(pub)
}
