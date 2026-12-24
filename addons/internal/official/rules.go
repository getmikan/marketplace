package official

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"

	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"

	"github.com/getmikan/marketplace/addons/spec"
)

// botRules is the file of the contract about the bot: its ceiling, what its grant of v2 becomes, and
// the checks it has to pass.
const botRules = "official/telegram.json"

const rulesFormat = 1

// rules are what botRules says, less the texts.
type rules struct {
	Format int `json:"format"`
	Addon  struct {
		Ref    string   `json:"ref"`
		Major  int      `json:"major"`
		Image  string   `json:"image"`
		Points []string `json:"points"`
	} `json:"addon"`
	Ceiling  []entry           `json:"ceiling"`
	Excluded map[string]string `json:"excluded"` // why, by a pattern of scopes
	V2       struct {
		Grant []string           `json:"grant"`
		Map   map[string][]entry `json:"map"`
	} `json:"v2"`
	CI []struct {
		ID string `json:"id"`
	} `json:"ci"`
}

// entry is a scope as the contract and the doc of an addon write it: its name alone, or an object.
type entry struct {
	Scope    string    `json:"scope"`
	Objects  oneOrMany `json:"objects"`
	Fields   []string  `json:"fields"`
	Required bool      `json:"required"`
	Note     string    `json:"ru"`
}

// UnmarshalJSON refuses a key it does not know: a condition passed by would let through what it is
// there to stop.
func (e *entry) UnmarshalJSON(b []byte) error {
	*e = entry{}
	if b[0] == '"' {
		return json.Unmarshal(b, &e.Scope)
	}
	type plain entry
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	return d.Decode((*plain)(e))
}

// oneOrMany is a list, or its only value by itself.
type oneOrMany []string

func (l *oneOrMany) UnmarshalJSON(b []byte) error {
	if b[0] != '"' {
		return json.Unmarshal(b, (*[]string)(l))
	}
	*l = make(oneOrMany, 1)
	return json.Unmarshal(b, &(*l)[0])
}

func (e entry) String() string { return scopeText(e.Scope, slices.Concat(e.Objects, e.Fields)) }

// covers says whether p asks for no more than e: of the same objects, and of no other fields.
func (e entry) covers(p manifest.Permission) bool {
	sameObjects := slices.Contains(e.Objects, p.Objects) || p.Objects == "" && len(e.Objects) == 0
	return e.Scope == p.Scope && sameObjects && e.hasFields(p)
}

func (e entry) hasFields(p manifest.Permission) bool {
	return !slices.ContainsFunc(p.Fields, func(f string) bool { return !slices.Contains(e.Fields, f) })
}

// askedBy says whether p asks for all of e.
func (e entry) askedBy(p manifest.Permission) bool {
	return e.covers(p) && !slices.ContainsFunc(e.Fields, func(f string) bool { return !slices.Contains(p.Fields, f) })
}

func scopeText(scope string, of []string) string {
	if len(of) == 0 {
		return scope
	}
	return scope + "{" + strings.Join(of, ", ") + "}"
}

// permissionText is a permission without its limits.
func permissionText(p manifest.Permission) string {
	var of []string
	if p.Objects != "" {
		of = append(of, p.Objects)
	}
	return scopeText(p.Scope, append(of, p.Fields...))
}

func loadRules() (*rules, error) {
	body, err := spec.Files.ReadFile(botRules)
	if err != nil {
		return nil, err
	}
	return readRules(body)
}

// readRules reads the file of the contract and holds its list of checks to those of this package.
func readRules(body []byte) (*rules, error) {
	var r rules
	if err := json.Unmarshal(body, &r); err != nil {
		return nil, fmt.Errorf("%s: %w", botRules, err)
	}
	if err := r.valid(); err != nil {
		return nil, fmt.Errorf("%s: %w", botRules, err)
	}
	return &r, nil
}

func (r *rules) valid() error {
	switch {
	case r.Format != rulesFormat:
		return fmt.Errorf("the format %d, want %d", r.Format, rulesFormat)
	case r.Addon.Ref != BotRef:
		return fmt.Errorf("it is of %q, want %s", r.Addon.Ref, BotRef)
	case len(r.Ceiling) == 0:
		return errors.New("no ceiling")
	}
	for _, scope := range r.V2.Grant {
		if _, ok := r.V2.Map[scope]; !ok {
			return fmt.Errorf("v2.map has no %s of v2.grant", scope)
		}
	}
	for pattern := range r.Excluded {
		if _, err := path.Match(pattern, ""); err != nil {
			return fmt.Errorf("excluded: %q: %w", pattern, err)
		}
	}
	return r.knownChecks()
}

// knownChecks wants the checks of the contract to be those of botChecks: one of the contract alone
// would go unchecked, and one of this package alone would be a rule nobody has written down.
func (r *rules) knownChecks() error {
	asked := map[string]bool{}
	for _, check := range r.CI {
		asked[check.ID] = true
		if !slices.ContainsFunc(botChecks, func(c botCheck) bool { return c.id == check.ID }) {
			return fmt.Errorf("ci: the check %q is not known here: write it before the catalog goes on", check.ID)
		}
	}
	for _, c := range botChecks {
		if !asked[c.id] {
			return fmt.Errorf("ci: the contract has no check %s any more: drop it here as well", c.id)
		}
	}
	return nil
}
