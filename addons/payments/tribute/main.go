// adapter-tribute is the payment adapter of mikan for the digital products of Tribute, on protocol v3
// (addons/payments/README.md).
package main

import (
	_ "embed"
	"time"

	"github.com/getmikan/marketplace/addons/internal/provider"
)

//go:embed mikan.addon.json
var manifestJSON []byte

func main() { provider.Main(manifestJSON, build) }

func build(provider.Deps) provider.Provider { return newTribute(time.Now()) }
