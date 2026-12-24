package provider_test

import (
	"context"

	"github.com/getmikan/marketplace/addons/internal/provider"
)

// shop is an adapter that does what the test says, and otherwise what goes well.
type shop struct {
	check   func(context.Context, *provider.Call) error
	invoice func(context.Context, *provider.Call, provider.InvoiceRequest) (provider.Invoice, error)
	status  func(context.Context, *provider.Call, string) (provider.Status, error)
	webhook func(context.Context, *provider.Call, provider.Notification) (string, error)
	refund  func(context.Context, *provider.Call, string, provider.Money) error
}

var rubles = provider.Money{Minor: 19900, Currency: "RUB"}

func (s *shop) Check(ctx context.Context, c *provider.Call) error {
	if s.check == nil {
		return nil
	}
	return s.check(ctx, c)
}

func (s *shop) CreateInvoice(ctx context.Context, c *provider.Call, r provider.InvoiceRequest) (provider.Invoice, error) {
	if s.invoice == nil {
		return provider.Invoice{ExternalID: "ext-1", PayURL: "https://pay.example.com/1"}, nil
	}
	return s.invoice(ctx, c, r)
}

func (s *shop) Status(ctx context.Context, c *provider.Call, externalID string) (provider.Status, error) {
	if s.status == nil {
		return provider.Status{Status: provider.StatusPaid, Amount: rubles}, nil
	}
	return s.status(ctx, c, externalID)
}

func (s *shop) Webhook(ctx context.Context, c *provider.Call, n provider.Notification) (string, error) {
	if s.webhook == nil {
		return "ext-1", nil
	}
	return s.webhook(ctx, c, n)
}

func (s *shop) Refund(ctx context.Context, c *provider.Call, externalID string, amount provider.Money) error {
	if s.refund == nil {
		return nil
	}
	return s.refund(ctx, c, externalID, amount)
}

// asking is a shop whose status is one request to the provider with the key.
func asking() *shop {
	return &shop{status: func(ctx context.Context, c *provider.Call, id string) (provider.Status, error) {
		_, err := c.Fetch(ctx, provider.Request{Method: "GET", URL: "https://api.example.com/invoices/" + id, Secrets: []string{"key"}})
		return provider.Status{Status: provider.StatusPending, Amount: rubles}, err
	}}
}
