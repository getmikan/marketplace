// Package spec holds the files of mikan's addon contract (spec/addons there) that the catalog,
// the registry and the stand-in panel of the tests read. cmd/specasset writes them from mikan's
// spec asset and SOURCE says which one: a rule changes there first, never here by hand.
package spec

import "embed"

// Files are the files by their paths in the contract, a YAML file as its JSON copy: scopes.json
// is scopes.yaml of mikan.
//
//go:embed *.json official/*.json
var Files embed.FS
