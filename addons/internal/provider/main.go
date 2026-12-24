package provider

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"

	addon "github.com/Miroshka000/mikan/sdk/addon-go"
	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"
)

// Deps are what an adapter is made with.
type Deps struct {
	Manifest *manifest.Manifest
}

// Main is the whole main of an adapter: it answers the host that asks what is in the image
// (--mikan-self-check), and otherwise works until the process is told to stop. template is
// mikan.addon.json.
func Main(template []byte, build func(Deps) Provider) {
	if addon.SelfCheck(Manifest(template)) {
		return
	}
	a, err := assemble(template, build)
	if err != nil {
		fmt.Fprintln(os.Stderr, "mikan:", err)
		os.Exit(1)
	}
	if a.Run(context.Background()) != nil { // it has written why to stderr
		os.Exit(1)
	}
}

// Run works as the adapter until ctx ends: Main for a test, whose opts lead to a panel of its own.
func Run(ctx context.Context, template []byte, build func(Deps) Provider, opts ...addon.Option) error {
	a, err := assemble(template, build, opts...)
	if err != nil {
		return err
	}
	return a.Run(ctx)
}

// assemble makes the addon of an adapter, or tells what in its manifest does not go with it.
func assemble(template []byte, build func(Deps) Provider, opts ...addon.Option) (*addon.App, error) {
	raw := Manifest(template)
	m, err := manifest.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("the manifest of the adapter: %w", err)
	}
	if m.Contributes.Payment == nil {
		return nil, errors.New("the manifest of the adapter has no contributes.payment")
	}
	s := &service{provider: build(Deps{Manifest: m}), payment: m.Contributes.Payment, fetches: make(chan struct{}, fetchesAtOnce)}
	if s.can(capRefund) {
		refunder, ok := s.provider.(Refunder)
		if !ok {
			return nil, errors.New("the manifest has the capability refund, and the adapter no method Refund")
		}
		s.refunder = refunder
	}
	a := addon.New(append([]addon.Option{addon.WithManifest(raw)}, opts...)...)
	for kind, does := range map[string]operation{
		"payment.check":   s.check,
		"payment.invoice": s.invoice,
		"payment.status":  s.status,
		"payment.webhook": s.webhook,
		"payment.refund":  s.refund,
	} {
		a.Handle(kind, s.handler(does))
	}
	return a, nil
}

// service answers the items of the lane payments by a provider.
type service struct {
	provider Provider
	refunder Refunder // nil without the capability
	payment  *manifest.Payment
	fetches  chan struct{} // the places of Call.Fetch
}

func (s *service) can(capability string) bool {
	return slices.Contains(s.payment.Capabilities, capability)
}
