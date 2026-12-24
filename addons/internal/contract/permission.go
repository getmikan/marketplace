package contract

import (
	"maps"
	"math"
	"slices"
	"strings"

	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"
)

// permission is a permission as a review counts it: with the defaults of its scope.
type permission struct {
	manifest.Permission
	scope *scope
	// objects is the selector asked or the default.
	objects string
	// segmentAsAll is a segment by what the addon may change itself (K2).
	segmentAsAll bool
}

// permission is nil for a scope the contract does not have.
func (r *Rules) permission(m *manifest.Manifest, p manifest.Permission) *permission {
	s := r.scopes[p.Scope]
	if s == nil {
		return nil
	}
	objects := s.objectsOf(p)
	return &permission{Permission: p, scope: s, objects: objects,
		segmentAsAll: objects == segment && slices.ContainsFunc(m.Permissions, func(o manifest.Permission) bool {
			return slices.Contains(r.selfWritable, o.Scope)
		})}
}

// reach is the selector the objects count as.
func (p *permission) reach() string {
	if p.segmentAsAll {
		return all
	}
	return p.objects
}

// covers says whether q has no objects beyond those of p: all covers every selector, and none of
// the rest covers another one (§4.1). The objects of a scope of refs are the addons they name.
func (p *permission) covers(q *permission) bool {
	return p.objects == all || p.objects == q.objects && (p.segmentAsAll || !q.segmentAsAll) &&
		!slices.ContainsFunc(q.Refs, func(ref string) bool { return !slices.Contains(p.Refs, ref) })
}

// named are the objects for a reason, "" for a scope without them.
func (p *permission) named() string {
	switch {
	case p.segmentAsAll:
		return "segment, which counts as all: the addon may change what a segment goes by"
	case len(p.Refs) > 0:
		return strings.Join(p.Refs, ", ")
	}
	return p.objects
}

func (p *permission) withObjects() string {
	if objects := p.named(); objects != "" {
		return " with objects " + objects
	}
	return ""
}

// limit is what the permission may spend of a limit. One that is no number counts as endless, so
// that it never passes for less than it is.
func (p *permission) limit(name string) int64 {
	asked, ok := p.Limits[name]
	if !ok {
		return p.scope.Limits[name].Default.n
	}
	n, err := amountOf(asked)
	if err != nil {
		return math.MaxInt64
	}
	return n
}

// manualIf are the conditions of the review the permission meets and had, nil for none, did not. A
// class of fields was looked at with the objects it came with: that of more of them is another right.
func (p *permission) manualIf(had *permission) []string {
	var reasons []string
	wider := had == nil || !had.covers(p)
	byObjects := wider && slices.Contains(p.scope.Review.ManualIf.Objects, p.reach())
	if byObjects {
		reasons = append(reasons, "scope "+p.Scope+p.withObjects())
	}
	for _, class := range p.Fields {
		reason := "scope " + p.Scope + " with fields " + class
		switch {
		case !slices.Contains(p.scope.Review.ManualIf.Fields, class):
		case had == nil || !slices.Contains(had.Fields, class):
			reasons = append(reasons, reason)
		case wider && !byObjects:
			reasons = append(reasons, reason+" and objects "+p.named()+" instead of "+had.named())
		}
	}
	return reasons
}

// beyond is how the permission reaches beyond had, by the axes of the consent to an update (§4.8).
func (p *permission) beyond(had *permission) []string {
	var reasons []string
	name := "scope " + p.Scope
	if !had.covers(p) {
		reasons = append(reasons, name+p.withObjects()+" instead of "+had.named())
	}
	for _, class := range p.Fields {
		if !slices.Contains(had.Fields, class) {
			reasons = append(reasons, name+" with fields "+class)
		}
	}
	for _, limit := range slices.Sorted(maps.Keys(p.scope.Limits)) {
		if p.limit(limit) > had.limit(limit) {
			reasons = append(reasons, name+" with a higher limit "+limit)
		}
	}
	return reasons
}
