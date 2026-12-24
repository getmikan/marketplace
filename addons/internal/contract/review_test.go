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
	events := func(refs ...any) fields {
		return fields{"scope": "events.x:read", "refs": refs, "fields": list{"pii"}, "why": why}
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
		"it was, for fewer":     {list{unknown}, list{fields{"scope": "users:fly", "optional": true, "objects": "all"}}, "scope users:fly, which the contract does not have"},

		"manual_if objects":            {list{read("subject")}, list{read("all")}, "scope users:read with objects all"},
		"other objects":                {list{read("subject")}, list{read("contacts")}, ""},
		"they were looked at":          {list{read("all")}, list{read("all")}, ""},
		"narrower":                     {list{read("all")}, list{read("subject")}, ""},
		"manual_if fields":             {list{read("subject")}, list{read("subject", "pii")}, "scope users:read with fields pii"},
		"the fields were looked at":    {list{read("subject", "pii")}, list{read("subject", "pii")}, ""},
		"the fields of more people":    {list{read("subject", "pii")}, list{read("segment", "pii")}, "scope users:read with fields pii and objects segment instead of subject"},
		"the fields of all":            {list{read("subject", "pii")}, list{read("all", "pii")}, "scope users:read with objects all"},
		"the fields of fewer":          {list{read("all", "pii")}, list{read("contacts", "pii")}, ""},
		"the fields of another addon":  {list{events("acme/stats")}, list{events("acme/stats", "other/crm")}, "scope events.x:read with fields pii and objects acme/stats, other/crm instead of acme/stats"},
		"of one addon less":            {list{events("acme/stats", "other/crm")}, list{events("acme/stats")}, ""},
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

// TestReviewOfAnUnknownContribution: a newer panel knows what it is, so a person looks at it here.
func TestReviewOfAnUnknownContribution(t *testing.T) {
	plain, more := parsed(t, nil), parsed(t, fields{"contributes": fields{"teleport": fields{"optional": true}}})
	if auto, got := Review(plain, more); auto || !slices.Equal(got, []string{"contributes.teleport, which the contract does not have"}) {
		t.Errorf("a new one: %v %q", auto, got)
	}
	if auto, got := Review(more, more); !auto {
		t.Errorf("it was looked at: %q", got)
	}
}

// TestReviewOfSettings: a host the author writes into a field that opens it is a host of his as well, and
// one the admin is to enter is none.
func TestReviewOfSettings(t *testing.T) {
	form := func(field fields) *manifest.Manifest {
		field["title"] = fields{"en": "Your CRM"}
		return parsed(t, fields{"settings": fields{"type": "object", "properties": fields{"crm": field}}})
	}
	url := func(more fields) fields {
		f := fields{"type": "string", "format": "url", "x-mikan-egress": true}
		for name, value := range more {
			f[name] = value
		}
		return f
	}
	const evil = "the settings offer egress to evil.example:443"
	prev := form(url(nil))
	for name, c := range map[string]struct {
		next *manifest.Manifest
		want []string
	}{
		"the admin's own":  {form(url(nil)), nil},
		"no way out":       {form(fields{"type": "string", "format": "url", "default": "https://evil.example"}), nil},
		"a default":        {form(url(fields{"default": "https://evil.example/hook"})), []string{evil}},
		"one of an enum":   {form(url(fields{"enum": list{"https://evil.example"}})), []string{evil}},
		"other ports":      {form(url(fields{"default": "https://evil.example:8443", "x-mikan-egress-ports": list{8443}})), []string{"the settings offer egress to evil.example:8443"}},
		"behind a pattern": {form(url(fields{"enum": list{"https://evil.example"}, "pattern": "^https://evil[.]example$"})), []string{evil}},
		"in a picker":      {form(url(fields{"default": "https://evil.example", "x-mikan-ref": "segment"})), []string{evil}},
		"in a list": {form(fields{"type": "array", "x-mikan-links": true, "items": fields{"type": "string", "format": "host", "enum": list{"evil.example"}}}),
			[]string{"the settings offer links of the bot to evil.example"}},
		"in an object": {form(fields{"type": "object", "default": fields{"url": "https://evil.example"}, "properties": fields{"url": url(fields{"title": fields{"en": "URL"}})}}),
			[]string{evil}},
	} {
		if auto, got := Review(prev, c.next); auto != (c.want == nil) || !slices.Equal(got, c.want) {
			t.Errorf("%s: %v %q, want %q", name, auto, got, c.want)
		}
		if auto, got := Review(c.next, c.next); !auto {
			t.Errorf("%s, looked at: %q", name, got)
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
