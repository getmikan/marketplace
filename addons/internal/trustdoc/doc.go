// Package trustdoc writes and reads the documents of trust v3 that the catalog and the registry
// of community addons publish: the root, the catalog's freshness, the docs of the addons and of
// their publishers, and the signed manifests of the versions. The forms are those of mikan's
// spec/addons/trust.yaml and trust/*.schema.json, and the panel and the host of mikan read them by
// the same rules, so what this package takes, a server takes, and what it refuses never comes out.
//
// The strict JSON, the keys, the signatures and the manifests are the SDK's (addontrust and
// manifest): there is no second reader of them here.
//
//	Origin.Publish        a release from a Draft: every file of it, the root signed
//	Origin.OpenSet        the way back: the whole chain, from the root to each manifest
//	SignTimestamp, OpenTimestamp   the catalog's freshness, which another key signs
//	Fill                  a manifest from its template in git and what the build has made
package trustdoc

import (
	"encoding/json"
	"fmt"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"time"
	"unicode/utf8"

	"github.com/Miroshka000/mikan/sdk/addon-go/addontrust"
)

const (
	format = 3
	day    = 24 * time.Hour
	// clockSkew is how far two clocks may lie apart (clock_skew_s of trust.yaml).
	clockSkew = time.Hour
	seqMax    = 1<<53 - 1 // what every language reads exactly

	docMax       = 1 << 20 // a root and the doc of an addon
	publisherMax = 64 << 10
	smallMax     = 4 << 10 // the freshness and a rotation
	sigMax       = 256     // a .sig file: 88 characters and a newline
)

// Origin is whose documents these are. The catalog and the registry publish the same files, each
// in a context of its own and by its own rules.
type Origin struct {
	name    string
	context addontrust.Context
	term    time.Duration
	tier    string
	catalog bool
}

var (
	// Catalog is the official catalog, of the addons of getmikan alone.
	Catalog = Origin{name: "catalog", context: addontrust.ContextCatalogIndex, term: 180 * day, tier: "official", catalog: true}
	// Registry is the registry of community addons.
	Registry = Origin{name: "registry", context: addontrust.ContextCommunityIndex, term: 7 * day, tier: "community"}
)

// OfficialNS is the namespace of the catalog, which no author may have.
const OfficialNS = "getmikan"

// The forms of the texts, by the patterns of the schemas.
var (
	formTime        = regexp.MustCompile(`^[0-9]{4}-(0[1-9]|1[0-2])-(0[1-9]|[12][0-9]|3[01])T([01][0-9]|2[0-3]):[0-5][0-9]:[0-5][0-9]Z$`)
	formRef         = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,38}/[a-z][a-z0-9-]{1,31}$`)
	formNS          = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,38}$`)
	formFingerprint = regexp.MustCompile(`^SHA256:[A-Za-z0-9+/]{42}[AEIMQUYcgkosw048]$`)
	formHex         = regexp.MustCompile(`^[0-9a-f]{64}$`)
	formDigest      = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
	formVersion     = regexp.MustCompile(`^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-[0-9A-Za-z-]+(\.[0-9A-Za-z-]+)*)?(\+[0-9A-Za-z-]+(\.[0-9A-Za-z-]+)*)?$`)
	formLang        = regexp.MustCompile(`^[a-z]{2,3}(-[A-Za-z0-9]{2,8})?$`)
	formScope       = regexp.MustCompile(`^[a-z][a-z0-9-]*(\.[a-z][a-z0-9-]*)*:[a-z][a-z0-9_.-]*$`)
	formRepo        = regexp.MustCompile(`^[a-z0-9.-]+(/[A-Za-z0-9._-]+){2,}$`)
	formCommit      = regexp.MustCompile(`^[0-9a-f]{40}([0-9a-f]{24})?$`)
)

// flaw is the first rule a document breaks: the JSON pointer of the value and what is wrong.
type flaw struct{ at, reason string }

func (f *flaw) under(prefix string) *flaw {
	if f == nil {
		return nil
	}
	return &flaw{at: prefix + f.at, reason: f.reason}
}

// of is the error of the document name, nil without a flaw.
func (f *flaw) of(name string) error {
	if f == nil {
		return nil
	}
	return fmt.Errorf("%s: at %q: %s", name, f.at, f.reason)
}

func firstFlaw(flaws ...*flaw) *flaw {
	if i := slices.IndexFunc(flaws, func(f *flaw) bool { return f != nil }); i >= 0 {
		return flaws[i]
	}
	return nil
}

func need(ok bool, at, reason string) *flaw {
	if ok {
		return nil
	}
	return &flaw{at: at, reason: reason}
}

func matches(at, value string, form *regexp.Regexp) *flaw {
	return need(form.MatchString(value), at, "want "+form.String())
}

func checkEach[T any](at string, items []T, check func(T) *flaw) *flaw {
	for i, item := range items {
		if f := check(item); f != nil {
			return f.under(at + "/" + strconv.Itoa(i))
		}
	}
	return nil
}

// checkUnique refuses two items of one key: no reader may pick one of the two.
func checkUnique[T any](at string, items []T, key func(T) string) *flaw {
	seen := make(map[string]bool, len(items))
	for i, item := range items {
		if seen[key(item)] {
			return &flaw{at: at + "/" + strconv.Itoa(i), reason: "it is there twice"}
		}
		seen[key(item)] = true
	}
	return nil
}

func checkSeq(at string, seq int64) *flaw {
	return need(seq >= 1 && seq <= seqMax, at, "want 1 or more, up to 2^53-1")
}

func checkText(at, text string, limit int) *flaw {
	n := utf8.RuneCountInString(text)
	return need(n >= 1 && n <= limit, at, "want 1 to "+strconv.Itoa(limit)+" characters")
}

func checkVersion(at, version string) *flaw {
	return firstFlaw(matches(at, version, formVersion), need(len(version) <= 64, at, "want at most 64 characters"))
}

func checkKey(at, key string) *flaw {
	if _, err := addontrust.ParsePublisherKey(key); err != nil {
		return &flaw{at: at, reason: err.Error()}
	}
	return nil
}

// checkTime wants the one form of a time, and a day the calendar has.
func checkTime(at, text string) *flaw {
	if f := matches(at, text, formTime); f != nil {
		return f
	}
	_, err := time.Parse(time.RFC3339, text)
	return need(err == nil, at, "the calendar has no such time")
}

// Time is t as the documents write it: in UTC, with whole seconds.
func Time(t time.Time) string { return t.UTC().Truncate(time.Second).Format(time.RFC3339) }

// timeOf reads a time checkTime has passed.
func timeOf(text string) time.Time {
	t, _ := time.Parse(time.RFC3339, text) // checked
	return t
}

// checkExpires wants an end no further ahead than a document of the kind may name.
func checkExpires(expires string, term time.Duration, now time.Time) *flaw {
	return firstFlaw(checkTime("/expires", expires),
		need(!timeOf(expires).After(now.Add(term+clockSkew)), "/expires", fmt.Sprintf("%s is over %d days ahead", expires, term/day)))
}

// checkNotEnded refuses a document that is out of date for every server.
func checkNotEnded(expires string, now time.Time) *flaw {
	return need(now.Before(timeOf(expires)), "/expires", "it ended at "+expires)
}

// encode writes a document out: the same one gives the same bytes on every run.
func encode(doc any) ([]byte, error) {
	b, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(b, '\n'), nil
}

// decode reads a document by the strict rules. What the form reads must be all the document says:
// a null, or an empty text where the field may only be left out, would read here as nothing and be
// refused by a server.
func decode(name string, b []byte, limit int, form any) error {
	if err := addontrust.DecodeStrict(b, limit, form); err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	again, err := encode(form)
	if err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	var said, read any
	if err := addontrust.DecodeStrict(b, limit, &said); err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	if err := addontrust.DecodeStrict(again, max(limit, len(again)), &read); err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	if !reflect.DeepEqual(said, read) {
		return fmt.Errorf("%s: a field in it is null or empty and should be left out", name)
	}
	return nil
}
