package contract

import (
	"fmt"
	"slices"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"
)

// point is an entry of points.yaml.
type point struct {
	Contributes string           `json:"contributes"`
	Tiers       []addonauth.Tier `json:"tiers"`
	Parts       map[string]part  `json:"parts"`
}

// part is a part of a point. One with a path of its own has the point's tiers unless it names
// others; one without a path that names tiers gives them the point's path, held to some hooks.
type part struct {
	Contributes  string           `json:"contributes"`
	Tiers        []addonauth.Tier `json:"tiers"`
	HooksAllowed []string         `json:"hooks_allowed"`
}

// contribution is who may declare a path of contributes.
type contribution struct {
	tiers []addonauth.Tier
	// hooks are the hooks of the tiers that have the path by a part of its point.
	hooks map[addonauth.Tier][]string
}

func (r *Rules) loadPoints(body []byte) error {
	var file struct {
		Format int              `json:"format"`
		Points map[string]point `json:"points"`
	}
	if err := decode(body, &file, &file.Format); err != nil {
		return err
	}
	r.contributions = map[string]contribution{}
	for name, p := range file.Points {
		if err := r.addPoint(p); err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
	}
	return nil
}

func (r *Rules) addPoint(p point) error {
	if err := knownTiers(p.Tiers); err != nil {
		return err
	}
	whole := contribution{tiers: p.Tiers, hooks: map[addonauth.Tier][]string{}}
	for name, sub := range p.Parts {
		tiers := sub.Tiers
		if len(tiers) == 0 {
			tiers = p.Tiers
		} else if err := knownTiers(tiers); err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		if sub.Contributes != "" {
			if err := r.addPath(sub.Contributes, contribution{tiers: tiers}); err != nil {
				return err
			}
			continue
		}
		for _, t := range sub.Tiers {
			whole.hooks[t] = append(whole.hooks[t], sub.HooksAllowed...)
		}
	}
	if p.Contributes == "" {
		return nil
	}
	return r.addPath(p.Contributes, whole)
}

func (r *Rules) addPath(path string, c contribution) error {
	if _, twice := r.contributions[path]; twice {
		return fmt.Errorf("contributes.%s is of two points", path)
	}
	r.contributions[path] = c
	return nil
}

// allows says whether an addon of the tier may declare the path.
func (c contribution) allows(tier addonauth.Tier) bool {
	_, byPart := c.hooks[tier]
	return byPart || slices.Contains(c.tiers, tier)
}

// allowsHook says whether the tier may declare the hook of the path.
func (c contribution) allowsHook(hook string, tier addonauth.Tier) bool {
	return slices.Contains(c.tiers, tier) || slices.Contains(c.hooks[tier], hook)
}
