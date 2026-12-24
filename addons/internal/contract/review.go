package contract

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"

	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"
)

// The rules of a registry for a scope (scopes.yaml, review.registry).
const (
	reviewAuto   = "auto"
	reviewManual = "manual"
	reviewNever  = "never"
)

// review is how the registry takes a scope. Under auto a permission with an object or a class of
// fields of ManualIf is looked at by hand all the same.
type review struct {
	Registry string   `json:"registry"`
	ManualIf manualIf `json:"manual_if"`
}

type manualIf struct {
	Objects []string `json:"objects"`
	Fields  []string `json:"fields"`
}

// UnmarshalJSON refuses a condition it does not know, which would otherwise let through what the
// contract wants looked at.
func (r *review) UnmarshalJSON(b []byte) error {
	type plain review
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	return d.Decode((*plain)(r))
}

func (r review) valid(s *scope) error {
	switch r.Registry {
	case reviewAuto, reviewManual, reviewNever:
	default:
		return fmt.Errorf("the review %q", r.Registry)
	}
	for _, selector := range r.ManualIf.Objects {
		if !slices.Contains(s.Objects.Allowed, selector) {
			return fmt.Errorf("the review of the selector %q, which the scope does not have", selector)
		}
	}
	for _, class := range r.ManualIf.Fields {
		if !slices.Contains(s.Fields.Optional, class) {
			return fmt.Errorf("the review of the class %q, which the scope does not have", class)
		}
	}
	return nil
}

// combo is a rule over a whole grant, of which only the one that widens a selector counts here.
type combo struct {
	SelfWritable map[string][]string `json:"self_writable"`
	Then         struct {
		TreatObjectsAs string `json:"treat_objects_as"`
	} `json:"then"`
}

// selfWritable are the scopes of the combo K2: next to one of them the addon may change what a
// segment goes by, so the segment counts as all.
func selfWritable(combos map[string]combo, scopes map[string]*scope) ([]string, error) {
	var found []string
	for name, c := range combos {
		if c.Then.TreatObjectsAs == "" {
			continue
		}
		if c.Then.TreatObjectsAs != all || found != nil || len(c.SelfWritable) == 0 {
			return nil, fmt.Errorf("%s widens a selector in a way this package does not know", name)
		}
		found = slices.Sorted(maps.Keys(c.SelfWritable))
	}
	if found == nil {
		return nil, errors.New("no combo says when a segment counts as all")
	}
	for _, s := range found {
		if scopes[s] == nil {
			return nil, fmt.Errorf("a segment by the scope %s, which is not there", s)
		}
	}
	return found, nil
}

// Review says whether the registry takes the manifest next without a person, and if not, why. prev
// is the version it has, nil for none. What prev had already was looked at then. Both are
// manifests manifest.Parse gave and Check has no problem with.
//
// It goes by what the manifests ask. A new key without a rotation, a moved repository and another
// owner are the registry's to notice.
func Review(prev, next *manifest.Manifest) (auto bool, why []string) {
	return current().Review(prev, next)
}

// Review is Review by these rules.
func (r *Rules) Review(prev, next *manifest.Manifest) (auto bool, why []string) {
	if prev == nil || prev.Ref != next.Ref {
		why = append(why, "the addon is new to the registry")
		prev = &manifest.Manifest{}
	}
	for _, p := range next.Permissions {
		why = append(why, r.permissionReasons(prev, next, p)...)
	}
	had := append(unknownContributions(prev), hostReasons(prev)...)
	now := append(unknownContributions(next), hostReasons(next)...) // the hosts may be thousands
	why = append(why, slices.DeleteFunc(now, func(reason string) bool { return slices.Contains(had, reason) })...)
	return len(why) == 0, why
}

// unknownContributions are those of a newer panel, which does with them what nobody here can tell.
func unknownContributions(m *manifest.Manifest) []string {
	var reasons []string
	for _, key := range m.Contributes.Unsupported {
		reasons = append(reasons, "contributes."+key+", which the contract does not have")
	}
	return reasons
}

// asksTheSame compares two permissions of a scope nobody here knows, so that any change counts.
func asksTheSame(a, b manifest.Permission) bool {
	a.Why, a.Optional, b.Why, b.Optional = nil, false, nil, false
	return reflect.DeepEqual(a, b)
}

func (r *Rules) permissionReasons(prev, next *manifest.Manifest, p manifest.Permission) []string {
	i := slices.IndexFunc(prev.Permissions, func(o manifest.Permission) bool { return o.Scope == p.Scope })
	name := "scope " + p.Scope
	now := r.permission(next, p)
	if now == nil {
		if i >= 0 && asksTheSame(prev.Permissions[i], p) { // looked at with prev
			return nil
		}
		return []string{name + ", which the contract does not have"}
	}
	var had *permission
	if i >= 0 {
		had = r.permission(prev, prev.Permissions[i])
	}
	switch now.scope.Review.Registry {
	case reviewNever:
		return []string{name + ", which the registry never takes"}
	case reviewManual:
		if had == nil {
			return []string{name + now.withObjects()}
		}
		return now.beyond(had)
	}
	return now.manualIf(had)
}

// hostReasons are the hosts the addon goes to, each with its port, those the bot links to and those
// the settings offer.
func hostReasons(m *manifest.Manifest) []string {
	var reasons []string
	for _, rule := range m.Egress {
		for _, port := range rule.Ports {
			reasons = append(reasons, fmt.Sprintf("egress to %s:%d", rule.Host, port))
		}
	}
	if m.Contributes.Bot != nil {
		for _, host := range m.Contributes.Bot.Links {
			reasons = append(reasons, "links of the bot to "+host)
		}
	}
	return append(reasons, offeredHosts(m.Settings)...)
}
