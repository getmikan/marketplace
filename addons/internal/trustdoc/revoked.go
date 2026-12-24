package trustdoc

import (
	"maps"
	"slices"
)

const revokedMax = 256 << 10

// Revoked is what a maintainer takes back, as the file in git that says so has it: revoked.v3.json
// of the catalog. Publish spreads it over the root and the docs.
type Revoked struct {
	Keys     []RevokedKey          `json:"keys" strict:"required"`
	Refs     []RevokedRef          `json:"refs" strict:"required"`
	Versions []RevokedVersionOfRef `json:"versions" strict:"required"`
	// MinSafe is the oldest version that may run, by ref.
	MinSafe map[string]string `json:"min_safe" strict:"required"`
}

// RevokedVersionOfRef takes back a version of an addon.
type RevokedVersionOfRef struct {
	Ref     string `json:"ref" strict:"required"`
	Version string `json:"version" strict:"required"`
	Reason  string `json:"reason" strict:"required"`
	At      string `json:"at" strict:"required"`
}

// ReadRevoked reads the file name.
func ReadRevoked(name string, body []byte) (Revoked, error) {
	var r Revoked
	if err := decode(name, body, revokedMax, &r); err != nil {
		return r, err
	}
	return r, firstFlaw(
		checkEach("/keys", r.Keys, RevokedKey.check),
		checkUnique("/keys", r.Keys, func(k RevokedKey) string { return k.FP }),
		checkEach("/refs", r.Refs, RevokedRef.check),
		checkUnique("/refs", r.Refs, func(k RevokedRef) string { return k.Ref }),
		checkEach("/versions", r.Versions, RevokedVersionOfRef.check),
		checkUnique("/versions", r.Versions, func(v RevokedVersionOfRef) string { return v.Ref + " " + v.Version }),
		checkMinSafe(r.MinSafe),
	).of(name)
}

func (v RevokedVersionOfRef) check() *flaw {
	return firstFlaw(matches("/ref", v.Ref, formRef), checkVersion("/version", v.Version), checkRevocation(v.Reason, v.At))
}

func checkMinSafe(versions map[string]string) *flaw {
	for _, ref := range slices.Sorted(maps.Keys(versions)) {
		if f := firstFlaw(matches("", ref, formRef), checkVersion("", versions[ref])); f != nil {
			return f.under("/min_safe/" + ref)
		}
	}
	return nil
}

// Revokes says whether the whole addon is taken back.
func (r Revoked) Revokes(ref string) bool {
	return slices.ContainsFunc(r.Refs, func(k RevokedRef) bool { return k.Ref == ref })
}

// RevokesKey says whether the key is taken back.
func (r Revoked) RevokesKey(key string) bool {
	return slices.ContainsFunc(r.Keys, func(k RevokedKey) bool { return k.FP == fingerprintOf(key) })
}

// Of are the versions of ref that are taken back.
func (r Revoked) Of(ref string) []RevokedVersion {
	var versions []RevokedVersion
	for _, v := range r.Versions {
		if v.Ref == ref {
			versions = append(versions, RevokedVersion{Version: v.Version, Reason: v.Reason, At: v.At})
		}
	}
	return versions
}
