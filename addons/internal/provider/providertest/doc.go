// Package providertest is the panel as a payment adapter of protocol v3 sees it, for the tests of
// the adapters and of their library. It holds the adapter to the contract of payment.provider: the
// queue with its lane payments, net/fetch with the secrets put in by the manifest, /verify, the KV
// store and the settings.
//
//	p := providertest.New(t, providertest.Config{
//		Manifest: manifestJSON,
//		Settings: map[string]any{"shop_id": "500100"},
//		Secrets:  map[string]string{"secret_key": "live_example_key"},
//		Provider: providertest.Handler(fake), // answers for the provider's hosts
//	})
//	p.Start(run)
//	result, err := p.Do(t.Context(), "payment.status", map[string]any{"external_id": "42"})
//
// Whatever the test asks, no byte the adapter gets, and no line of its journal, may have the value
// of a secret in it: the test fails otherwise.
//
// Replay plays the goldens recorded from the adapters of protocol v1 (Golden), and Live asks the
// provider itself.
package providertest
