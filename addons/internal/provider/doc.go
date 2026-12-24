// Package provider is what the payment adapters of protocol v3 have in common: the lane payments of
// the panel's queue on mikan's Go SDK, the way to the provider through the panel, the signatures of
// notifications, the errors and the journal. An adapter implements Provider, and Main does the rest.
//
//	//go:embed mikan.addon.json
//	var manifestJSON []byte
//
//	func main() {
//		provider.Main(manifestJSON, func(provider.Deps) provider.Provider { return yooKassa{} })
//	}
//
// An adapter never has a key of its provider in hand. It names the secrets of its manifest: Call.Fetch
// has the panel put them into a request, and Call.Verify has it check a signature by one.
//
// The contract with the panel is internal, for these adapters alone: addons/payments/README.md.
package provider
