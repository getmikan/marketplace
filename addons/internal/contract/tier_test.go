package contract

import (
	"slices"
	"strings"
	"testing"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"
	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"
)

func TestCheck(t *testing.T) {
	hooks := func(points ...string) fields {
		var items list
		for _, p := range points {
			items = append(items, fields{"point": p})
		}
		return fields{"contributes": fields{"hooks": items}}
	}
	permission := func(p fields) fields { return fields{"permissions": list{p}} }
	for name, c := range map[string]struct {
		more fields
		tier addonauth.Tier
		// want are the pointer and a part of the reason of each problem.
		want [][2]string
	}{
		"nothing asked":              {nil, addonauth.TierCommunity, nil},
		"a scope of ov":              {permission(fields{"scope": "users.link:read", "why": why}), addonauth.TierCommunity, [][2]string{{"/permissions/0/scope", "not for the tier community"}}},
		"the same at verified":       {permission(fields{"scope": "users.link:read", "why": why}), addonauth.TierVerified, [][2]string{{"/permissions/0/scope", "never takes"}}},
		"a scope there is not":       {permission(fields{"scope": "users:fly"}), addonauth.TierCommunity, [][2]string{{"/permissions/0/scope", "no scope users:fly"}}},
		"one the addon does without": {permission(fields{"scope": "users:fly", "optional": true}), addonauth.TierCommunity, nil},
		"a scope twice": {fields{"permissions": list{fields{"scope": "service:read"}, fields{"scope": "service:read"}}}, addonauth.TierCommunity,
			[][2]string{{"/permissions/1/scope", "repeats"}}},
		"a selector the scope has not": {permission(fields{"scope": "users:write", "objects": "contacts", "why": why}), addonauth.TierCommunity,
			[][2]string{{"/permissions/0/objects", "no selector contacts"}}},
		"a class the scope has not": {permission(fields{"scope": "users:write", "fields": list{"pii"}, "why": why}), addonauth.TierCommunity,
			[][2]string{{"/permissions/0/fields/0", "no fields of the class pii"}}},

		"the most of a limit":   {permission(fields{"scope": "users:write", "limits": fields{"changes_per_day": 1000}, "why": why}), addonauth.TierCommunity, nil},
		"a limit over the most": {permission(fields{"scope": "users:write", "limits": fields{"changes_per_day": 1001}, "why": why}), addonauth.TierCommunity, [][2]string{{"/permissions/0/limits/changes_per_day", "at most 1000"}}},
		"a size over the most":  {permission(fields{"scope": "users:grant", "limits": fields{"bytes_per_day": "100.1TiB"}, "why": why}), addonauth.TierCommunity, [][2]string{{"/permissions/0/limits/bytes_per_day", "at most"}}},
		"a size without end":    {permission(fields{"scope": "users:grant", "limits": fields{"bytes_per_day": strings.Repeat("9", 4000) + "TiB"}, "why": why}), addonauth.TierCommunity, [][2]string{{"/permissions/0/limits/bytes_per_day", "want a size"}}},
		"a size for a number":   {permission(fields{"scope": "users:grant", "limits": fields{"days_per_day": "1GiB"}, "why": why}), addonauth.TierCommunity, [][2]string{{"/permissions/0/limits/days_per_day", "not a size"}}},
		"another's limit":       {permission(fields{"scope": "users:write", "limits": fields{"days_per_day": 1}, "why": why}), addonauth.TierCommunity, [][2]string{{"/permissions/0/limits/days_per_day", "no such limit"}}},
		"a limit of the admin":  {permission(fields{"scope": "users:create", "limits": fields{"tariffs": 1}, "why": why}), addonauth.TierCommunity, [][2]string{{"/permissions/0/limits/tariffs", "the admin picks"}}},

		"no why at sens":             {permission(fields{"scope": "users:write"}), addonauth.TierCommunity, [][2]string{{"/permissions/0/why", "users:write is sens"}}},
		"a why that shows nothing":   {permission(fields{"scope": "users:write", "why": fields{"en": "\u200b\u3164\u2800 "}}), addonauth.TierCommunity, [][2]string{{"/permissions/0/why", "say in ru or en"}}},
		"no why at low":              {permission(fields{"scope": "users:read"}), addonauth.TierCommunity, nil},
		"no why at low with pii":     {permission(fields{"scope": "users:read", "fields": list{"pii"}}), addonauth.TierCommunity, [][2]string{{"/permissions/0/why", "users:read is sens"}}},
		"no why at low for everyone": {permission(fields{"scope": "users:read", "objects": "all"}), addonauth.TierCommunity, [][2]string{{"/permissions/0/why", "users:read is sens"}}},

		"the holder of the bot":     {fields{"permissions": list{fields{"scope": "bot:holder", "why": why}}, "contributes": fields{"bot": fields{"holder": true}}}, addonauth.TierCommunity, nil},
		"a payment adapter":         {fields{"contributes": fields{"payment": fields{"currencies": list{"RUB"}, "api_hosts": list{"api.acme.dev"}, "checkout_hosts": list{"pay.acme.dev"}}}}, addonauth.TierCommunity, [][2]string{{"/contributes/payment", "not for the tier community"}}},
		"a hook of the tier":        {hooks("before.trial"), addonauth.TierCommunity, nil},
		"a hook of ov":              {hooks("before.trial", "before.invoice"), addonauth.TierCommunity, [][2]string{{"/contributes/hooks/1/point", "before.invoice is not for the tier community"}}},
		"the same hook at verified": {hooks("before.invoice"), addonauth.TierVerified, nil},
		"servers of a policy":       {fields{"contributes": fields{"transform": fields{"servers": true}}}, addonauth.TierCommunity, [][2]string{{"/contributes/transform/servers", "not for the tier community"}}},
		"another's in the catalog":  {nil, addonauth.TierOfficial, [][2]string{{"/ref", "getmikan alone"}}},
	} {
		t.Run(name, func(t *testing.T) {
			got := Check(parsed(t, c.more), c.tier)
			if !slices.EqualFunc(got, c.want, func(p Problem, want [2]string) bool {
				return p.Pointer == want[0] && strings.Contains(p.Reason, want[1])
			}) {
				t.Errorf("%v, want %v", got, c.want)
			}
		})
	}
}

func TestReserved(t *testing.T) {
	for ns, free := range map[string][]addonauth.Tier{
		"acme": {addonauth.TierCommunity, addonauth.TierVerified}, "getmikan": {addonauth.TierOfficial},
		"mikan": nil, "core": nil, "legacy": nil, "x": nil, "local": nil,
	} {
		for _, tier := range []addonauth.Tier{addonauth.TierOfficial, addonauth.TierVerified, addonauth.TierCommunity} {
			if Reserved(ns, tier) == slices.Contains(free, tier) && (ns != "acme" || tier != addonauth.TierOfficial) {
				t.Errorf("%s at %s: reserved %v", ns, tier, Reserved(ns, tier))
			}
		}
	}
	m := &manifest.Manifest{Ref: "getmikan/telegram"}
	if got := Check(m, addonauth.TierCommunity); len(got) != 1 || got[0].Pointer != "/ref" {
		t.Errorf("getmikan at community: %v", got)
	}
}
