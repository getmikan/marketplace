// The payment adapter of YooKassa for the mikan panel, on protocol v3 (addons/payments/README.md).
package main

import (
	_ "embed"

	"github.com/getmikan/marketplace/addons/internal/provider"
)

//go:embed mikan.addon.json
var manifestJSON []byte

func build(provider.Deps) provider.Provider { return yooKassa{} }

func main() { provider.Main(manifestJSON, build) }
