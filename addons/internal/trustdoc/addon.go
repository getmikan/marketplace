package trustdoc

import (
	"fmt"
	"slices"

	"github.com/Miroshka000/mikan/sdk/addon-go/addontrust"
)

// Addon is addon.<ns>.<name>.json: the versions of an addon and what is revoked of it. It has no
// signature of its own, the root holds it by its sha256.
type Addon struct {
	Format    int              `json:"format" strict:"required"`
	Ref       string           `json:"ref" strict:"required"`
	Publisher PublisherRef     `json:"publisher" strict:"required"`
	Versions  []Version        `json:"versions" strict:"required"` // newest first
	MinSafe   string           `json:"min_safe_version,omitempty"`
	Revoked   []RevokedVersion `json:"revoked,omitempty"`
	// AutoInstall is the grant of the official bot, the catalog's alone.
	AutoInstall *AutoInstall `json:"auto_install,omitempty"`
	// The author's repository on GitHub and the numbers of it and of its owner, the registry's alone.
	Repo    string `json:"repo,omitempty"`
	RepoID  int64  `json:"repo_id,omitempty"`
	OwnerID int64  `json:"owner_id,omitempty"`
}

// PublisherRef is the publisher of an addon: his key now, and his doc when he has one.
type PublisherRef struct {
	NS        string `json:"ns" strict:"required"`
	Key       string `json:"key" strict:"required"`
	Doc       string `json:"doc,omitempty"`
	DocSHA256 string `json:"doc_sha256,omitempty"`
}

// Version is a version of an addon: its manifest by the sha256, with the author's signature, and
// the image the manifest names.
type Version struct {
	Version        string  `json:"version" strict:"required"`
	ManifestSHA256 string  `json:"manifest_sha256" strict:"required"`
	ManifestSig    string  `json:"manifest_sig" strict:"required"`
	Digest         string  `json:"digest" strict:"required"`
	PublishedAt    string  `json:"published_at" strict:"required"`
	Source         *Source `json:"source,omitempty"`
}

// Source is what a version was built from.
type Source struct {
	Repo   string `json:"repo" strict:"required"`
	Commit string `json:"commit" strict:"required"`
}

// RevokedVersion takes back a version.
type RevokedVersion struct {
	Version string `json:"version" strict:"required"`
	Reason  string `json:"reason" strict:"required"`
	At      string `json:"at" strict:"required"`
}

// Newest is the newest version of the addon.
func (a Addon) Newest() Version {
	return slices.MaxFunc(a.Versions, func(x, y Version) int { return CompareVersions(x.Version, y.Version) })
}

// Trim sorts the versions, newest first, and leaves keep of them. The one min_safe_version names is
// never dropped: servers that must leave an older one may be told to go to that very version.
func (a *Addon) Trim(keep int) {
	a.Versions = slices.Clone(a.Versions)
	slices.SortStableFunc(a.Versions, func(x, y Version) int { return CompareVersions(y.Version, x.Version) })
	for i := len(a.Versions) - 1; i > 0 && len(a.Versions) > keep; i-- {
		if a.Versions[i].Version != a.MinSafe {
			a.Versions = slices.Delete(a.Versions, i, i+1)
		}
	}
}

// OpenAddon reads the doc of an entry of a root, which holds it by its sha256.
func (o Origin) OpenAddon(e Entry, body []byte) (Addon, error) {
	var a Addon
	if sum := SHA256(body); sum != e.DocSHA256 {
		return a, fmt.Errorf("%s: sha256 %s, the root has %s", e.Doc, sum, e.DocSHA256)
	}
	if err := decode(e.Doc, body, docMax, &a); err != nil {
		return a, err
	}
	return a, o.checkAddon(a, e.Ref).of(e.Doc)
}

func (o Origin) checkAddon(a Addon, ref string) *flaw {
	return firstFlaw(
		need(a.Format == format, "/format", "want 3"),
		need(a.Ref == ref, "/ref", "not the ref of its entry"),
		a.Publisher.check(ref).under("/publisher"),
		need(len(a.Versions) >= 1, "/versions", "want at least one version"),
		checkEach("/versions", a.Versions, Version.check),
		checkUnique("/versions", a.Versions, func(v Version) string { return v.Version }),
		a.checkRevoked(),
		need(o.catalog || a.AutoInstall == nil, "/auto_install", "the catalog's alone"),
		a.AutoInstall.check().under("/auto_install"),
		o.checkRepo(a),
	)
}

func (a Addon) checkRevoked() *flaw {
	if a.MinSafe != "" {
		if f := checkVersion("/min_safe_version", a.MinSafe); f != nil {
			return f
		}
	}
	return firstFlaw(
		checkEach("/revoked", a.Revoked, func(r RevokedVersion) *flaw {
			return firstFlaw(checkVersion("/version", r.Version), checkRevocation(r.Reason, r.At))
		}),
		checkUnique("/revoked", a.Revoked, func(r RevokedVersion) string { return r.Version }),
	)
}

func (o Origin) checkRepo(a Addon) *flaw {
	if o.catalog {
		return need(a.Repo == "" && a.RepoID == 0 && a.OwnerID == 0, "/repo", "the registry's alone")
	}
	return firstFlaw(checkRepo("/repo", a.Repo), checkSeq("/repo_id", a.RepoID), checkSeq("/owner_id", a.OwnerID))
}

func checkRepo(at, repo string) *flaw {
	return firstFlaw(matches(at, repo, formRepo), need(len(repo) <= 256, at, "want at most 256 characters"))
}

func (p PublisherRef) check(ref string) *flaw {
	return firstFlaw(
		need(p.NS == Namespace(ref), "/ns", "not the namespace of the ref"),
		checkKey("/key", p.Key),
		need(p.Doc == "" || p.Doc == PublisherFile(p.NS), "/doc", "want "+PublisherFile(p.NS)),
		need((p.Doc == "") == (p.DocSHA256 == ""), "/doc", "doc and doc_sha256 come together"),
		need(p.DocSHA256 == "" || formHex.MatchString(p.DocSHA256), "/doc_sha256", "want "+formHex.String()),
	)
}

func (v Version) check() *flaw {
	_, sigErr := addontrust.ParseSig(v.ManifestSig)
	return firstFlaw(
		checkVersion("/version", v.Version),
		matches("/manifest_sha256", v.ManifestSHA256, formHex),
		need(sigErr == nil, "/manifest_sig", "want base64 of 64 bytes"),
		matches("/digest", v.Digest, formDigest),
		checkTime("/published_at", v.PublishedAt),
		v.Source.check().under("/source"),
	)
}

func (s *Source) check() *flaw {
	if s == nil {
		return nil
	}
	return firstFlaw(checkRepo("/repo", s.Repo), matches("/commit", s.Commit, formCommit))
}
