package provider

import (
	"context"
	"net/http"
)

// Provider is one payment provider. An *Error says what the panel makes of a failure; any other error
// is a provider that could not be reached (CodeProviderUnavailable). The text of either goes into the
// journal: it has neither settings in it nor anything of the buyer.
type Provider interface {
	// Check asks the provider whether it takes the settings of c and the secrets, which may not be saved
	// yet. An *Error without Retry is what the admin reads in the form.
	Check(ctx context.Context, c *Call) error
	// CreateInvoice opens an invoice, one for each IdempotencyKey however often it is asked.
	CreateInvoice(ctx context.Context, c *Call, r InvoiceRequest) (Invoice, error)
	// Status is what the provider says of an invoice now. The panel believes nothing else of a payment.
	Status(ctx context.Context, c *Call, externalID string) (Status, error)
	// Webhook proves that n is the provider's and names the invoice it is about, "" for none. A forged
	// one is BadRequest. One that could not be checked is an error with Retry: the provider sends it
	// again.
	Webhook(ctx context.Context, c *Call, n Notification) (externalID string, err error)
}

// Refunder is a Provider whose manifest has the capability refund.
type Refunder interface {
	// Refund gives back amount of an invoice, once however often the same amount is asked.
	Refund(ctx context.Context, c *Call, externalID string, amount Money) error
}

// The capabilities of a manifest the library goes by.
const (
	capRefund        = "refund"
	capReceiptEmail  = "receipt_email"
	capTelegramBuyer = "telegram_buyer"
)

// InvoiceRequest is an invoice to open, with what it has checked by the manifest.
type InvoiceRequest struct {
	PaymentID      int64
	IdempotencyKey string // up to 64 visible characters of ASCII
	Amount         Money
	Description    string
	// ReturnURL is where the buyer comes back to, WebhookURL where the panel takes the provider's
	// notifications; either may be "".
	ReturnURL, WebhookURL string
	ReceiptEmail          string // "" unless the buyer pays on the website, with the capability receipt_email
	BrowserCheckout       bool   // with browser_checkout
	TgID                  int64  // the buyer in Telegram, with telegram_buyer
}

// Invoice is an invoice opened at the provider.
type Invoice struct {
	ExternalID string // up to 256 visible characters of ASCII
	PayURL     string // https, on one of the manifest's checkout_hosts
}

// The statuses of an invoice.
const (
	StatusPending  = "pending"
	StatusPaid     = "paid"
	StatusCanceled = "canceled"
	StatusRefunded = "refunded"
)

// Status is an invoice as the provider has it. The amount goes with every status.
type Status struct {
	Status string
	Amount Money
}

// Notification is a notification as it came to the panel.
type Notification struct {
	// RemoteIP is where it came from, by the panel's own reading of the connection.
	RemoteIP string
	Header   http.Header
	Body     []byte

	secrets map[string]string // the name of the secret a header came with, by the header
}

// SecretHeader is the name of the secret whose very value came in the header name, "" for none. The
// panel compares them and takes the header out of Header, so what a sender writes there himself is
// never here.
func (n Notification) SecretHeader(name string) string {
	return n.secrets[http.CanonicalHeaderKey(name)]
}
