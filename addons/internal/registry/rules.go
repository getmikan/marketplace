package registry

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"
	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"

	"github.com/getmikan/marketplace/addons/internal/contract"
	"github.com/getmikan/marketplace/addons/internal/github"
	"github.com/getmikan/marketplace/addons/internal/trustdoc"
)

// What the tier community may have of egress, by hosts of mikan's egress.yaml, which is not in the
// asset of spec/.
const (
	egressMax  = 16
	maskPrefix = "*."
)

// textsMax bounds the name and the description of an addon in the root, which has those of every
// addon and may be 1 MiB in all: without it the texts of three addons fill the root, and the
// registry takes nothing more of anybody.
const textsMax = 16 << 10

// proposal is what a release would change in the registry. With no files it changes nothing.
type proposal struct {
	files github.Change
	why   []string // for a person to look at, nil when it may go to main by itself
	note  string   // what it does, in a line
}

// judge holds a release to the rules and says what it changes. Its error is why the registry takes
// nothing of the release, with a pull request or without.
func (t *Tree) judge(src *Source, now time.Time) (proposal, error) {
	m := src.Manifest
	if err := t.checkOwner(src); err != nil {
		return proposal{}, err
	}
	if err := t.checkRevoked(m); err != nil {
		return proposal{}, err
	}
	was, known := t.listings[m.Ref]
	if have, ok := was.version(m.Version); ok {
		return was.again(src, have)
	}
	if known && trustdoc.CompareVersions(m.Version, was.newest().Version) <= 0 {
		return proposal{}, fmt.Errorf("version %s of %s is not newer than %s", m.Version, m.Ref, was.newest().Version)
	}
	if err := checkManifest(m); err != nil {
		return proposal{}, err
	}
	return t.advance(src, was, now)
}

func (t *Tree) checkRevoked(m *manifest.Manifest) error {
	switch safe := t.revoked.MinSafe[m.Ref]; {
	case t.revoked.Revokes(m.Ref):
		return fmt.Errorf("%s is revoked", m.Ref)
	case slices.ContainsFunc(t.revoked.Of(m.Ref), func(r trustdoc.RevokedVersion) bool { return r.Version == m.Version }):
		return fmt.Errorf("version %s is revoked", m.Version)
	case safe != "" && trustdoc.CompareVersions(m.Version, safe) < 0:
		return fmt.Errorf("version %s is below %s, the oldest that may run", m.Version, safe)
	}
	return nil
}

// again is a release of a version the registry has, which stays as it was published. Only the name of
// the repository may have changed since.
func (l Listing) again(src *Source, have trustdoc.Version) (proposal, error) {
	switch {
	case trustdoc.SHA256(src.Signed.Body) != have.ManifestSHA256:
		return proposal{}, fmt.Errorf("version %s of %s has other bytes than when it came out: a change needs a new version", have.Version, l.Ref)
	case l.RepoID != src.Repo.ID:
		return proposal{}, fmt.Errorf("version %s of %s is listed from %s", have.Version, l.Ref, l.Repo)
	case l.Repo == src.Repo.Name():
		return proposal{}, nil
	}
	why := l.moved(src.Repo)
	l.Repo = src.Repo.Name()
	body, err := encode(l)
	return proposal{files: github.Change{listingPath(l.Ref): body}, why: why, note: "move " + l.Ref}, err
}

// moved says how the repository of the addon has changed.
func (l Listing) moved(repo github.Repo) []string {
	switch {
	case l.RepoID != repo.ID:
		return []string{fmt.Sprintf("the addon comes from another repository, %s with id %d (it was %s with id %d)", repo.Name(), repo.ID, l.Repo, l.RepoID)}
	case l.Repo != repo.Name():
		return []string{fmt.Sprintf("the repository is now %s (it was %s)", repo.Name(), l.Repo)}
	}
	return nil
}

// advance is a version the registry does not have: the listing with it, its manifest, and its
// publisher when he is new or his key is.
func (t *Tree) advance(src *Source, was Listing, now time.Time) (proposal, error) {
	m := src.Manifest
	p, whyKey, fresh, err := t.signer(src, now)
	if err != nil {
		return proposal{}, err
	}
	prev, err := t.newestManifest(was)
	if err != nil {
		return proposal{}, err
	}
	next := proposal{files: github.Change{}, note: fmt.Sprintf("add %s %s", m.Ref, m.Version)}
	// Whose the addon is comes first: a pull request does not list every reason of a long manifest.
	if whyKey != "" {
		next.why = append(next.why, whyKey)
	}
	if prev != nil {
		next.note = fmt.Sprintf("update %s %s to %s", m.Ref, prev.Version, m.Version)
		next.why = append(next.why, was.moved(src.Repo)...)
	}
	next.why = append(next.why, foreignSource(prev, m, src.Repo)...)
	_, asked := contract.Review(prev, m)
	next.why = append(next.why, asked...)

	list := trustdoc.Addon{Versions: []trustdoc.Version{trustdoc.NewVersion(src.Signed, m, src.PublishedAt)}, MinSafe: t.revoked.MinSafe[m.Ref]}
	if !fresh {
		list.Versions = append(list.Versions, was.Versions...)
	}
	list.Trim(keepVersions)
	listing := Listing{Format: listingFormat, Ref: m.Ref, Repo: src.Repo.Name(), RepoID: src.Repo.ID, OwnerID: src.Repo.Owner.ID, Versions: list.Versions}
	return next, t.write(next.files, src.Signed, was, listing, p)
}

// write puts the files of the listing next instead of was into files, with the manifest of its new
// version and its publisher.
func (t *Tree) write(files github.Change, signed trustdoc.Signed, was, next Listing, p trustdoc.Publisher) error {
	for _, v := range was.Versions {
		if _, stays := next.version(v.Version); !stays {
			name := manifestPath(v.ManifestSHA256)
			files[name], files[name+trustdoc.SigSuffix] = nil, nil
		}
	}
	name := manifestPath(trustdoc.SHA256(signed.Body))
	files[name], files[name+trustdoc.SigSuffix] = signed.Body, signed.Sig
	var err error
	if files[listingPath(next.Ref)], err = encode(next); err != nil {
		return err
	}
	if known, ok := t.publishers[p.NS]; ok && known.Key == p.Key {
		return nil
	}
	files[publisherPath(p.NS)], err = encode(p)
	return err
}

// newestManifest is the manifest of the newest version of the listing, nil when it has none.
func (t *Tree) newestManifest(l Listing) (*manifest.Manifest, error) {
	if len(l.Versions) == 0 {
		return nil, nil
	}
	signed, err := t.signed(l.newest().ManifestSHA256)
	if err != nil {
		return nil, err
	}
	return manifest.Parse(signed.Body)
}

// foreignSource says that the version is built from another repository than its own, which the consent
// window shows the admin as where the code is.
func foreignSource(prev, m *manifest.Manifest, repo github.Repo) []string {
	if m.Source == nil || strings.EqualFold(m.Source.Repo, repo.Name()) {
		return nil
	}
	if prev != nil && prev.Source != nil && prev.Source.Repo == m.Source.Repo {
		return nil
	}
	return []string{fmt.Sprintf("it names %s as its source, which is not its repository", m.Source.Repo)}
}

// checkManifest refuses what no addon of the registry may have. What the panel alone can tell, such
// as the combinations of scopes, is left to it.
func checkManifest(m *manifest.Manifest) error {
	if problems := contract.Check(m, addonauth.TierCommunity); len(problems) > 0 {
		errs := make([]error, len(problems))
		for i, p := range problems {
			errs[i] = errors.New(p.String())
		}
		return errors.Join(errs...)
	}
	if m.Runtime.Type != manifest.RuntimeContainer {
		return fmt.Errorf("/runtime/type: the registry has addons that run as a container, not as %s", m.Runtime.Type)
	}
	if !publicImage(m.Runtime.Image) {
		return errors.New("/runtime/image: the image is not on a public registry")
	}
	if len(m.Egress) > egressMax {
		return fmt.Errorf("/egress: at most %d hosts", egressMax)
	}
	for i, rule := range m.Egress {
		if strings.HasPrefix(rule.Host, maskPrefix) {
			return fmt.Errorf("/egress/%d/host: a mask is not for the tier %s: name each host", i, addonauth.TierCommunity)
		}
	}
	return checkTexts(m)
}

// checkTexts bounds what the addon takes of the root, by the bytes the root has it in.
func checkTexts(m *manifest.Manifest) error {
	size := 0
	for _, text := range []manifest.Text{m.Name, m.Description} {
		b, err := json.Marshal(text)
		if err != nil {
			return err
		}
		size += len(b)
	}
	if size > textsMax {
		return fmt.Errorf("/description: the name and the description take %d bytes of the registry's index in all their languages, at most %d", size, textsMax)
	}
	return nil
}

// publicImage says whether the host an image names, Docker Hub when it names none, is a public one:
// the host of an admin pulls it on the author's word, and that must not reach into his network. A
// public name may still lead there, which the panel looks at right before the pull.
func publicImage(image string) bool {
	host, _, named := strings.Cut(image, "/")
	if !named || !strings.ContainsAny(host, ".:") && host != "localhost" {
		return true
	}
	host, _, _ = strings.Cut(host, ":")
	labels := strings.Split(host, ".")
	last := labels[len(labels)-1]
	// A resolver reads a name that ends in a number as an address, 127.1 and 0x7f.1 as well, and no
	// registry worth the name is known by its address alone.
	address := strings.Trim(last, "0123456789") == "" || strings.HasPrefix(last, "0x")
	return len(labels) > 1 && last != "localhost" && !address
}
