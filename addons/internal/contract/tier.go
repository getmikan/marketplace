package contract

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"unicode"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"
	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"
)

// hooksPath is the path of contributes whose items are held to a tier one by one.
const hooksPath = "hooks"

// Problem is what an addon of a tier may not have in its manifest.
type Problem struct {
	// Pointer is the JSON pointer of the field.
	Pointer string
	// Reason says what is wrong, for the author. It holds no text of the manifest but names the
	// schema keeps to ASCII letters and digits.
	Reason string
}

func (p Problem) String() string { return p.Pointer + ": " + p.Reason }

// Check gives what the contract does not let an addon of the tier have. m is one manifest.Parse
// gave: its paths of contributes come from there.
func Check(m *manifest.Manifest, tier addonauth.Tier) []Problem { return current().Check(m, tier) }

// Check is Check by these rules.
func (r *Rules) Check(m *manifest.Manifest, tier addonauth.Tier) []Problem {
	c := check{rules: r, tier: tier}
	switch ns, _, _ := strings.Cut(m.Ref, "/"); {
	case Reserved(ns, tier):
		c.add("/ref", "the namespace %s is reserved", ns)
	case tier == addonauth.TierOfficial && ns != officialNamespace:
		c.add("/ref", "the catalog has the addons of %s alone", officialNamespace)
	}
	for i, p := range m.Permissions {
		at := fmt.Sprintf("/permissions/%d", i)
		if slices.ContainsFunc(m.Permissions[:i], func(o manifest.Permission) bool { return o.Scope == p.Scope }) {
			c.add(at+"/scope", "%s repeats: one permission holds all of a scope", p.Scope)
			continue
		}
		c.permission(at, p)
	}
	c.contributions(&m.Contributes)
	return c.problems
}

// check is one run of Check.
type check struct {
	rules    *Rules
	tier     addonauth.Tier
	problems []Problem
}

func (c *check) add(pointer, reason string, args ...any) {
	c.problems = append(c.problems, Problem{pointer, fmt.Sprintf(reason, args...)})
}

func (c *check) permission(at string, p manifest.Permission) {
	s, known := c.rules.scopes[p.Scope]
	switch {
	case !known && p.Optional: // the panel installs the addon without it
		return
	case !known:
		c.add(at+"/scope", "the contract has no scope %s", p.Scope)
		return
	case !slices.Contains(s.Tiers, c.tier):
		c.add(at+"/scope", "%s is not for the tier %s", p.Scope, c.tier)
	case s.Review.Registry == reviewNever && c.tier != addonauth.TierOfficial:
		c.add(at+"/scope", "the registry never takes %s", p.Scope)
	}
	if p.Objects != "" && !slices.Contains(s.Objects.Allowed, p.Objects) {
		c.add(at+"/objects", "%s has no selector %s", p.Scope, p.Objects)
	}
	for i, class := range p.Fields {
		if !slices.Contains(s.Fields.Optional, class) {
			c.add(fmt.Sprintf("%s/fields/%d", at, i), "%s gives no fields of the class %s", p.Scope, class)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(p.Limits)) {
		if _, err := c.rules.asked(s, name, p.Limits[name]); err != nil {
			c.add(at+"/limits/"+name, "%s: %v", p.Scope, err)
		}
	}
	if d := s.danger(p, c.tier); d >= sens && !readable(p.Why["ru"]) && !readable(p.Why["en"]) {
		c.add(at+"/why", "%s is %s here: say in ru or en why the addon needs it", p.Scope, d)
	}
}

// danger is the level of a permission by itself (§4.2): the highest of the scope's base, or what
// it is for the tier, of its selector and of its fields.
func (s *scope) danger(p manifest.Permission, tier addonauth.Tier) danger {
	d := s.Danger.Base
	if byTier, ok := s.Danger.Tiers[tier]; ok {
		d = byTier
	}
	d = max(d, s.Danger.Objects[s.objectsOf(p)])
	for _, class := range p.Fields {
		d = max(d, s.Danger.Fields[class])
	}
	return d
}

// objectsOf is the selector of a permission, the scope's default when it names none.
func (s *scope) objectsOf(p manifest.Permission) string {
	if p.Objects == "" {
		return s.Objects.Default
	}
	return p.Objects
}

func (c *check) contributions(asked *manifest.Contributes) {
	for _, path := range asked.Paths {
		at := "/contributes/" + strings.ReplaceAll(path, ".", "/")
		held, known := c.rules.contributions[path]
		if !known {
			c.add(at, "the contract has no point for it")
			continue
		}
		if !held.allows(c.tier) {
			c.add(at, "it is not for the tier %s", c.tier)
			continue
		}
		if path != hooksPath {
			continue
		}
		for i, h := range asked.Hooks {
			if !held.allowsHook(h.Point, c.tier) {
				c.add(fmt.Sprintf("%s/%d/point", at, i), "the hook %s is not for the tier %s", h.Point, c.tier)
			}
		}
	}
}

// blankPattern is the Braille pattern without dots, a symbol that looks like a space.
const blankPattern = '\u2800'

// readable says whether a text shows anything: a why of invisible characters explains nothing,
// and the panel refuses it.
func readable(s string) bool {
	return strings.ContainsFunc(s, func(r rune) bool {
		return unicode.In(r, unicode.L, unicode.N, unicode.P, unicode.S) && r != blankPattern &&
			r != unicode.ReplacementChar && !unicode.Is(unicode.Other_Default_Ignorable_Code_Point, r)
	})
}
