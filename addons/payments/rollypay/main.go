// adapter-rollypay is the payment adapter of mikan for RollyPay, on protocol v3 (addons/payments/README.md).
package main

import (
	_ "embed"

	"github.com/getmikan/marketplace/addons/internal/provider"
)

//go:embed mikan.addon.json
var manifestJSON []byte

func main() { provider.Main(manifestJSON, build) }

func build(provider.Deps) provider.Provider { return rollyPay{} }
