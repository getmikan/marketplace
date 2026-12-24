package contract

import (
	"slices"
	"strings"
	"testing"

	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"
)

func TestReviewOfAScope(t *testing.T) {
	grant := func(more fields) fields {
		p := fields{"scope": "users:grant", "why": why}
		for name, value := range more {
			p[name] = value
		}
		return p
	}
	days := func(n int) fields { return grant(fields{"limits": fields{"days_per_day": n}}) }
	bytes := func(size string) fields { return grant(fields{"limits": fields{"bytes_per_day": size}}) }
	read := func(objects string, classes ...any) fields {
		p := fields{"scope": "users:read", "objects": objects}
		if classes != nil {
			p["fields"] = classes
		}
		return p
	}
	annotate, unknown := fields{"scope": "users:annotate"}, fields{"scope": "users:fly", "optional": true}
	for name, c := range map[string]struct {
		prev, next list
		// want is the start of the one reason, empty for none.
		want string
	}{
		"nothing new":           {list{read("subject")}, list{read("subject")}, ""},
		"a scope of auto":       {nil, list{read("subject")}, ""},
		"a scope of manual":     {nil, list{days(1)}, "scope users:grant with objects subject"},
		"it stays":              {list{days(5)}, list{days(5)}, ""},
		"the holder of the bot": {nil, list{fields{"scope": "bot:holder"}}, "scope bot:holder"},
		"a scope of never":      {list{fields{"scope": "users.link:read"}}, list{fields{"scope": "users.link:read"}}, "scope users.link:read, which the registry never takes"},
		"a scope there is not":  {nil, list{unknown}, "scope users:fly, which the contract does not have"},
		"it was looked at":      {list{unknown}, list{unknown}, ""},

		"manual_if objects":            {list{read("subject")}, list{read("all")}, "scope users:read with objects all"},
		"other objects":                {list{read("subject")}, list{read("contacts")}, ""},
		"they were looked at":          {list{read("all")}, list{read("all")}, ""},
		"narrower":                     {list{read("all")}, list{read("subject")}, ""},
		"manual_if fields":             {list{read("subject")}, list{read("subject", "pii")}, "scope users:read with fields pii"},
		"the fields were looked at":    {list{read("subject", "pii")}, list{read("subject", "pii")}, ""},
		"a segment":                    {nil, list{read("segment")}, ""},
		"a segment the addon moves in": {list{read("segment")}, list{read("segment"), annotate}, "scope users:read with objects segment, which counts as all"},
		"it was one before":            {list{read("segment"), annotate}, list{read("segment"), annotate}, ""},

		"manual, more objects":      {list{grant(nil)}, list{grant(fields{"objects": "all"})}, "scope users:grant with objects all instead of subject"},
		"manual, the default spelt": {list{grant(nil)}, list{grant(fields{"objects": "subject"})}, ""},
		"manual, a higher limit":    {list{grant(nil)}, list{days(31)}, "scope users:grant with a higher limit days_per_day"},
		"manual, the limit left":    {list{days(5)}, list{grant(nil)}, "scope users:grant with a higher limit days_per_day"},
		"manual, a lower limit":     {list{days(31)}, list{days(5)}, ""},
		"manual, a larger size":     {list{bytes("900MiB")}, list{bytes("1.5GiB")}, "scope users:grant with a higher limit bytes_per_day"},
		"manual, a smaller size":    {list{bytes("1.5GiB")}, list{bytes("900MiB")}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			auto, got := Review(asking(t, c.prev...), asking(t, c.next...))
			if auto != (c.want == "") || (len(got) == 0) != auto || !auto && (len(got) != 1 || !strings.HasPrefix(got[0], c.want)) {
				t.Errorf("%v %q, want %q", auto, got, c.want)
			}
		})
	}
}

func TestReviewOfHosts(t *testing.T) {
	going := func(egress list, links ...any) *manifest.Manifest {
		return parsed(t, fields{"egress": egress, "contributes": fields{"bot": fields{"links": links}}})
	}
	api, other := fields{"host": "api.acme.dev"}, fields{"host": "evil.example"}
	prev := going(list{api}, "acme.dev")
	for name, c := range map[string]struct {
		next *manifest.Manifest
		want []string
	}{
		"the same":           {going(list{api}, "acme.dev"), nil},
		"fewer":              {parsed(t, nil), nil},
		"a new host":         {going(list{api, other}, "acme.dev"), []string{"egress to evil.example:443"}},
		"a new port":         {going(list{fields{"host": "api.acme.dev", "ports": list{443, 8443}}}, "acme.dev"), []string{"egress to api.acme.dev:8443"}},
		"a new link":         {going(list{api}, "acme.dev", "evil.example"), []string{"links of the bot to evil.example"}},
		"a link from egress": {going(list{api}, "acme.dev", "api.acme.dev"), []string{"links of the bot to api.acme.dev"}},
	} {
		if auto, got := Review(prev, c.next); auto != (c.want == nil) || !slices.Equal(got, c.want) {
			t.Errorf("%s: %v %q, want %q", name, auto, got, c.want)
		}
	}
}

// TestReviewOfANewAddon: there is nothing to go by, so all the review looks at is a reason, and
// the addon itself is one.
func TestReviewOfANewAddon(t *testing.T) {
	if auto, got := Review(nil, parsed(t, nil)); auto || len(got) != 1 {
		t.Errorf("an addon that asks nothing: %v %q", auto, got)
	}
	another := asking(t, fields{"scope": "bot:holder", "why": why})
	another.Ref = "acme/bot"
	if auto, got := Review(another, asking(t, fields{"scope": "bot:holder", "why": why})); auto || len(got) != 2 {
		t.Errorf("after a version of another addon: %v %q", auto, got)
	}
}
