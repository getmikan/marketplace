package contract

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"sync"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"

	"github.com/getmikan/marketplace/addons/spec"
)

// format is the format of the files this package reads.
const format = 1

// all is the selector of every object, segment the one of a predicate the admin picks (§4.1).
const (
	all     = "all"
	segment = "segment"
)

// Rules are the rules of the contract a manifest is checked by.
type Rules struct {
	scopes  map[string]*scope
	budgets map[string]budget
	// contributions are the points and their parts by their path of contributes.
	contributions map[string]contribution
	// selfWritable are the scopes by which an addon changes what a segment goes by (K2).
	selfWritable []string
}

// scope is an entry of scopes.yaml.
type scope struct {
	Objects struct {
		Allowed []string `json:"allowed"`
		Default string   `json:"default"`
	} `json:"objects"`
	Fields struct {
		Optional []string `json:"optional"`
	} `json:"fields"`
	Danger struct {
		Base    danger                    `json:"base"`
		Objects map[string]danger         `json:"objects"`
		Fields  map[string]danger         `json:"fields"`
		Tiers   map[addonauth.Tier]danger `json:"tiers"`
	} `json:"danger"`
	Tiers  []addonauth.Tier `json:"tiers"`
	Limits map[string]limit `json:"limits"`
	Review review           `json:"review"`
}

// danger is a level of danger (§4.2), 0 for one a file does not give.
type danger int

const (
	low danger = iota + 1
	sens
	crit
)

func (d *danger) UnmarshalText(text []byte) error {
	i := slices.Index([]string{"low", "sens", "crit"}, string(text))
	if i < 0 {
		return fmt.Errorf("the danger %q", text)
	}
	*d = low + danger(i)
	return nil
}

func (d danger) String() string { return [...]string{"unknown", "low", "sens", "crit"}[d] }

// current are the rules of addons/spec, which the build has in it.
var current = sync.OnceValue(func() *Rules {
	r, err := Load(spec.Files)
	if err != nil {
		panic("contract: the files of the build: " + err.Error())
	}
	return r
})

// Load reads the rules of files laid out as addons/spec. It refuses what it does not understand
// of a rule: one passed by would let through what it is there to stop.
func Load(files fs.FS) (*Rules, error) {
	var r Rules
	for _, read := range []struct {
		name string
		load func(body []byte) error
	}{{"budgets.json", r.loadBudgets}, {"scopes.json", r.loadScopes}, {"points.json", r.loadPoints}} {
		body, err := fs.ReadFile(files, read.name)
		if err != nil {
			return nil, err
		}
		if err := read.load(body); err != nil {
			return nil, fmt.Errorf("%s: %w", read.name, err)
		}
	}
	return &r, nil
}

// decode reads a file of the format this package knows into file, which has it at have.
func decode(body []byte, file any, have *int) error {
	if err := json.Unmarshal(body, file); err != nil {
		return err
	}
	if *have != format {
		return fmt.Errorf("the format %d, want %d", *have, format)
	}
	return nil
}

func (r *Rules) loadBudgets(body []byte) error {
	var file struct {
		Format  int               `json:"format"`
		Budgets map[string]budget `json:"budgets"`
	}
	err := decode(body, &file, &file.Format)
	r.budgets = file.Budgets
	return err
}

func (r *Rules) loadScopes(body []byte) error {
	var file struct {
		Format int               `json:"format"`
		Combos map[string]combo  `json:"combos"`
		Scopes map[string]*scope `json:"scopes"`
	}
	if err := decode(body, &file, &file.Format); err != nil {
		return err
	}
	if len(file.Scopes) == 0 {
		return errors.New("no scopes")
	}
	for name, s := range file.Scopes {
		if s == nil {
			return fmt.Errorf("%s: empty", name)
		}
		if err := s.valid(r.budgets); err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
	}
	r.scopes = file.Scopes
	var err error
	r.selfWritable, err = selfWritable(file.Combos, file.Scopes)
	return err
}

func (s *scope) valid(budgets map[string]budget) error {
	if s.Danger.Base == 0 {
		return errors.New("no base danger")
	}
	if err := knownTiers(s.Tiers); err != nil {
		return err
	}
	if s.Objects.Default != "" && !slices.Contains(s.Objects.Allowed, s.Objects.Default) {
		return fmt.Errorf("the default selector %q is not allowed", s.Objects.Default)
	}
	for name, l := range s.Limits {
		if err := l.valid(name, budgets); err != nil {
			return err
		}
	}
	return s.Review.valid(s)
}

func knownTiers(tiers []addonauth.Tier) error {
	if len(tiers) == 0 {
		return errors.New("no tiers")
	}
	for _, t := range tiers {
		switch t {
		case addonauth.TierCore, addonauth.TierOfficial, addonauth.TierVerified, addonauth.TierCommunity, addonauth.TierLocal:
		default:
			return fmt.Errorf("the tier %q", t)
		}
	}
	return nil
}
