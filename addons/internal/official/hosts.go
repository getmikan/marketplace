package official

import (
	"fmt"
	"maps"
	"slices"

	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"
)

// Changes says what next asks for that prev did not, with a plus, and what it gives up, with a
// minus: the permissions and the hosts. prev is nil for an addon the catalog does not have.
func Changes(prev, next *manifest.Manifest) []string {
	var was []string
	if prev != nil {
		was = asks(prev)
	}
	now := asks(next)
	var changes []string
	for _, a := range now {
		if !slices.Contains(was, a) {
			changes = append(changes, "+ "+a)
		}
	}
	for _, a := range was {
		if !slices.Contains(now, a) {
			changes = append(changes, "- "+a)
		}
	}
	return changes
}

// asks is what an addon may do and where it goes, a line for each.
func asks(m *manifest.Manifest) []string {
	var lines []string
	for _, p := range m.Permissions {
		lines = append(lines, "permission "+limitedText(p))
	}
	for _, host := range egressHosts(m) {
		lines = append(lines, "egress "+host)
	}
	if pay := m.Contributes.Payment; pay != nil {
		for _, host := range pay.APIHosts {
			lines = append(lines, "api_hosts "+host)
		}
		for _, host := range pay.CheckoutHosts {
			lines = append(lines, "checkout_hosts "+host)
		}
	}
	return lines
}

// limitedText is a permission with all that bounds it.
func limitedText(p manifest.Permission) string {
	var of []string
	if p.Objects != "" {
		of = append(of, p.Objects)
	}
	of = slices.Concat(of, p.Refs, p.Fields)
	for _, name := range slices.Sorted(maps.Keys(p.Limits)) {
		limit := p.Limits[name]
		if limit.Size == "" {
			of = append(of, fmt.Sprintf("%s %d", name, limit.N))
		} else {
			of = append(of, name+" "+limit.Size)
		}
	}
	return scopeText(p.Scope, of)
}

func egressHosts(m *manifest.Manifest) []string {
	var hosts []string
	for _, rule := range m.Egress {
		for _, port := range rule.Ports {
			hosts = append(hosts, fmt.Sprintf("%s:%d", rule.Host, port))
		}
	}
	return hosts
}
