// The payment adapter of Cardlink for the mikan panel, on protocol v3 (addons/payments/README.md).
package main

import (
	_ "embed"

	"github.com/getmikan/marketplace/addons/internal/provider"
)

//go:embed mikan.addon.json
var manifestJSON []byte

func main() { provider.Main(manifestJSON, build) }

func build(provider.Deps) provider.Provider { return cardlink{} }
