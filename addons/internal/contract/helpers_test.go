package contract

import (
	"encoding/json"
	"testing"

	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"
)

type (
	fields map[string]any
	list   []any
)

var why = fields{"en": "To do its work"}

// parsed is a manifest of acme/shop with the fields given besides those every one has.
func parsed(t *testing.T, more fields) *manifest.Manifest {
	t.Helper()
	doc := fields{
		"manifest": 3, "ref": "acme/shop", "version": "1.0.0",
		"name": fields{"en": "Shop"}, "description": fields{"en": "Sells"},
		"publisher": fields{"ns": "acme", "key": "ed25519:MCowBQYDK2VwAyEA2Ms8lqKe/oZm3IE5CoD2uJxTPbLoCRKlr6kJYrFnDDI="},
		"engines":   fields{"addon-api": ">=3.0 <4"},
		"runtime": fields{"type": "container", "image": "ghcr.io/acme/shop",
			"digest": "sha256:0000000000000000000000000000000000000000000000000000000000000000"},
	}
	for name, value := range more {
		doc[name] = value
	}
	body, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	m, err := manifest.Parse(body)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func asking(t *testing.T, permissions ...any) *manifest.Manifest {
	return parsed(t, fields{"permissions": append(list{}, permissions...)})
}
