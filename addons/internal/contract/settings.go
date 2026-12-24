package contract

import (
	"fmt"
	"slices"

	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"
)

// offeredHosts are the hosts the author himself writes into a field that opens the host of its value:
// a default, or one of an enum. The admin approves such a host as he saves the form, but he did not
// come up with it: it is the author's as much as one of egress.
func offeredHosts(form *manifest.Settings) []string {
	const field = "field"
	var offered []string
	for _, f := range form.All() {
		one := manifest.Settings{Properties: map[string]*manifest.Field{field: loose(f)}}
		for _, value := range written(f) {
			for _, opened := range one.OpenedHosts(map[string]any{field: value}) {
				offered = append(offered, offers(opened)...)
			}
		}
	}
	slices.Sort(offered)
	return slices.Compact(offered)
}

func offers(opened manifest.OpenedHost) []string {
	var ways []string
	if opened.Links {
		ways = append(ways, "the settings offer links of the bot to "+opened.Host)
	}
	if opened.Egress {
		for _, port := range opened.Ports {
			ways = append(ways, fmt.Sprintf("the settings offer egress to %s:%d", opened.Host, port))
		}
	}
	return ways
}

// written are the values of a field the manifest has itself.
func written(f *manifest.Field) []any {
	values := slices.Clone(f.Enum)
	if f.Default != nil {
		values = append(values, f.Default)
	}
	if f.Items != nil {
		for _, item := range written(f.Items) {
			values = append(values, []any{item})
		}
	}
	return values
}

// loose is a field that takes any value of its type. Each value is checked by itself here, and with
// long patterns and enums an author would make that the work of minutes; a picker of objects the panel
// does not have yet takes no value now and will take one later.
func loose(f *manifest.Field) *manifest.Field {
	bare := *f
	bare.Pattern, bare.Enum, bare.Ref = "", nil, ""
	if f.Items != nil {
		bare.Items = loose(f.Items)
	}
	bare.Properties = make(map[string]*manifest.Field, len(f.Properties))
	for name, p := range f.Properties {
		bare.Properties[name] = loose(p)
	}
	return &bare
}
