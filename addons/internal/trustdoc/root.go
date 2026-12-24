package trustdoc

import (
	"crypto/ed25519"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addontrust"
)

// Root is index.v3.json: the addons a release has, each by the sha256 of its doc, and what is
// revoked. An addon that is gone from it is revoked for whoever installed it from here.
type Root struct {
	Format        int          `json:"format" strict:"required"`
	Seq           int64        `json:"seq" strict:"required"`
	Expires       string       `json:"expires" strict:"required"`
	TimestampKeys []string     `json:"timestamp_keys,omitempty"` // the catalog's alone
	Addons        []Entry      `json:"addons" strict:"required"`
	RevokedKeys   []RevokedKey `json:"revoked_keys,omitempty"`
	RevokedRefs   []RevokedRef `json:"revoked_refs,omitempty"`
}

// Entry is an addon in a root.
type Entry struct {
	Ref       string  `json:"ref" strict:"required"`
	IID       string  `json:"iid,omitempty"` // the catalog's alone
	Tier      string  `json:"tier" strict:"required"`
	Doc       string  `json:"doc" strict:"required"`
	DocSHA256 string  `json:"doc_sha256" strict:"required"`
	Summary   Summary `json:"summary" strict:"required"`
}

// Summary is what a list of addons shows without their docs: the texts of the newest version.
type Summary struct {
	Name        map[string]string `json:"name" strict:"required"`
	Description map[string]string `json:"description" strict:"required"`
	Version     string            `json:"version" strict:"required"`
}

// RevokedKey takes back whatever the key of the fingerprint signed.
type RevokedKey struct {
	FP     string `json:"fp" strict:"required"`
	Reason string `json:"reason" strict:"required"`
	At     string `json:"at" strict:"required"`
}

// RevokedRef takes back a whole addon.
type RevokedRef struct {
	Ref    string `json:"ref" strict:"required"`
	Reason string `json:"reason" strict:"required"`
	At     string `json:"at" strict:"required"`
}

// signRoot writes r out and signs it.
func (o Origin) signRoot(r Root, key ed25519.PrivateKey) (Signed, error) {
	body, err := encode(r)
	if err != nil {
		return Signed{}, err
	}
	return sign(o.context, key, body)
}

// OpenRoot reads a root the key signed. One past its end is read as well: the next release begins
// with the last one, however old that is, and CheckCurrent tells the two apart.
func (o Origin) OpenRoot(s Signed, key ed25519.PublicKey, now time.Time) (Root, error) {
	if _, err := s.verify(o.context, key); err != nil {
		return Root{}, fmt.Errorf("%s: %w", RootFile, err)
	}
	var r Root
	if err := decode(RootFile, s.Body, docMax, &r); err != nil {
		return Root{}, err
	}
	if err := firstFlaw(o.checkRoot(r), checkTermOf(r.Expires, o.term, now)).of(RootFile); err != nil {
		return Root{}, err
	}
	return r, nil
}

func checkTermOf(expires string, term time.Duration, now time.Time) *flaw {
	if f := checkTime("/expires", expires); f != nil {
		return f
	}
	return checkTerm(expires, term, now)
}

// CheckCurrent refuses a root that is out of date.
func (r Root) CheckCurrent(now time.Time) error { return checkNotEnded(r.Expires, now).of(RootFile) }

// Until is how long the root lasts from now.
func (r Root) Until(now time.Time) time.Duration { return timeOf(r.Expires).Sub(now) }

// Lists says whether the root has the addon ref.
func (r Root) Lists(ref string) bool {
	return slices.ContainsFunc(r.Addons, func(e Entry) bool { return e.Ref == ref })
}

func (o Origin) checkRoot(r Root) *flaw {
	return firstFlaw(
		need(r.Format == format, "/format", "want 3"),
		checkSeq("/seq", r.Seq),
		checkTime("/expires", r.Expires),
		need(o.catalog || r.TimestampKeys == nil, "/timestamp_keys", "the catalog's alone"),
		need(!o.catalog || len(r.TimestampKeys) >= 1 && len(r.TimestampKeys) <= 4, "/timestamp_keys", "want 1 to 4 keys"),
		checkEach("/timestamp_keys", r.TimestampKeys, func(key string) *flaw { return checkKey("", key) }),
		checkUnique("/timestamp_keys", r.TimestampKeys, func(key string) string { return key }),
		checkEach("/addons", r.Addons, o.checkEntry),
		checkUnique("/addons", r.Addons, func(e Entry) string { return e.Ref }),
		checkEach("/revoked_keys", r.RevokedKeys, RevokedKey.check),
		checkUnique("/revoked_keys", r.RevokedKeys, func(k RevokedKey) string { return k.FP }),
		checkEach("/revoked_refs", r.RevokedRefs, RevokedRef.check),
		checkUnique("/revoked_refs", r.RevokedRefs, func(k RevokedRef) string { return k.Ref }),
	)
}

func (o Origin) checkEntry(e Entry) *flaw {
	_, name := splitRef(e.Ref)
	iid := ""
	if o.catalog {
		iid = name // so no two addons of the catalog have one iid
	}
	return firstFlaw(
		matches("/ref", e.Ref, formRef),
		need(o.catalog == (Namespace(e.Ref) == OfficialNS), "/ref", "the addons of getmikan, and they alone, are in the catalog"),
		need(e.IID == iid, "/iid", "want the name of the ref in the catalog, and none in the registry"),
		need(e.Tier == o.tier, "/tier", "want "+o.tier),
		need(e.Doc == AddonFile(e.Ref), "/doc", "want "+AddonFile(e.Ref)),
		matches("/doc_sha256", e.DocSHA256, formHex),
		checkTexts("/summary/name", e.Summary.Name),
		checkTexts("/summary/description", e.Summary.Description),
		checkVersion("/summary/version", e.Summary.Version),
	)
}

// checkTexts wants a text by language, in Russian or English at least.
func checkTexts(at string, texts map[string]string) *flaw {
	for _, lang := range slices.Sorted(maps.Keys(texts)) {
		if f := firstFlaw(matches("", lang, formLang), checkText("", texts[lang], 2000)); f != nil {
			return f.under(at + "/" + lang)
		}
	}
	return firstFlaw(need(len(texts) <= 32, at, "want at most 32 languages"),
		need(texts["ru"] != "" || texts["en"] != "", at, "want ru or en"))
}

func (k RevokedKey) check() *flaw {
	return firstFlaw(matches("/fp", k.FP, formFingerprint), checkRevocation(k.Reason, k.At))
}

func (r RevokedRef) check() *flaw {
	return firstFlaw(matches("/ref", r.Ref, formRef), checkRevocation(r.Reason, r.At))
}

func checkRevocation(reason, at string) *flaw {
	return firstFlaw(checkText("/reason", reason, 500), checkTime("/at", at))
}

// CheckTimestampKeys refuses a list of the keys of the freshness that no root may name.
func CheckTimestampKeys(keys []string) error {
	return firstFlaw(
		need(len(keys) >= 1 && len(keys) <= 4, "", "want 1 to 4 keys of the catalog's freshness"),
		checkEach("", keys, func(key string) *flaw { return checkKey("", key) }),
		checkUnique("", keys, func(key string) string { return key }),
	).of("timestamp_keys")
}

// revokes says whether the root revokes the key of a fingerprint.
func (r Root) revokes(fp string) bool {
	return slices.ContainsFunc(r.RevokedKeys, func(k RevokedKey) bool { return k.FP == fp })
}

// parseKeys reads keys CheckTimestampKeys or checkRoot has passed.
func parseKeys(texts []string) []ed25519.PublicKey {
	keys := make([]ed25519.PublicKey, len(texts))
	for i, text := range texts {
		keys[i], _ = addontrust.ParsePublisherKey(text) // checked
	}
	return keys
}
