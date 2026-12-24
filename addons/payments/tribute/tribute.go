package main

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/kv"
	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"

	"github.com/getmikan/marketplace/addons/internal/provider"
)

// tribute is the API of Tribute (https://wiki.tribute.tg/for-content-creators/api-documentation) for an
// author. Tribute makes no invoices. A digital product has one price and one link, and a purchase of it
// names the buyer's Telegram account. So an invoice here is a product of the invoice's price, bought by
// the account the panel names; Tribute's signed notification of the purchase pays it (book.go).
type tribute struct {
	// warmUntil is when the adapter knows the invoices that were open before it started.
	warmUntil time.Time
	// inHand are the ids of the purchases that are being given to an invoice.
	inHand sync.Map
}

const (
	// warmup is how long after a start a purchase that matches no invoice is sent back to Tribute, to be
	// delivered again. The panel asks about every open invoice at least every ten minutes, and that is how
	// the adapter learns of those the adapter of protocol v1 has made.
	warmup = 15 * time.Minute
	// anyCurrency goes with an amount nobody reads: the contract wants one with every status.
	anyCurrency = "RUB"
)

func newTribute(started time.Time) *tribute { return &tribute{warmUntil: started.Add(warmup)} }

// Check lists the products, which takes the key and nothing else, and wants the ones the admin named to
// be digital products of this account that can be bought.
func (t *tribute) Check(ctx context.Context, c *provider.Call) error {
	products, err := listProducts(ctx, c)
	if err != nil {
		return err
	}
	for _, id := range slices.Sorted(maps.Keys(named(c.Settings))) {
		if !slices.ContainsFunc(products, func(p product) bool { return p.ID == id && p.forSale() }) {
			return provider.BadSettings("products", fmt.Sprintf("product %d is not for sale", id)).At("products", manifest.Text{
				"ru": fmt.Sprintf("Товар %d — не одобренный цифровой товар этого аккаунта Tribute", id),
				"en": fmt.Sprintf("Product %d is not an approved digital product of this Tribute account", id),
			})
		}
	}
	return nil
}

// CreateInvoice finds the product of the invoice's price and gives its link. Nothing is made at Tribute,
// so the same request again opens nothing twice.
func (t *tribute) CreateInvoice(ctx context.Context, c *provider.Call, r provider.InvoiceRequest) (provider.Invoice, error) {
	products, err := listProducts(ctx, c)
	if err != nil {
		return provider.Invoice{}, err
	}
	p, ok := pick(products, named(c.Settings), r.Amount)
	if !ok {
		return provider.Invoice{}, provider.Refused("tribute_no_product",
			fmt.Sprintf("Tribute has no approved digital product priced %s %s: create one", provider.FormatMinor(r.Amount.Minor), r.Amount.Currency))
	}
	page := p.page()
	if page == "" {
		return provider.Invoice{}, provider.ProviderUnavailable("Tribute gave no link to the product")
	}
	inv := invoice{product: p.ID, buyer: r.TgID, payment: r.PaymentID}
	if err := (book{c.KV}).open(ctx, inv, p.unpaid()); err != nil {
		return provider.Invoice{}, err
	}
	return provider.Invoice{ExternalID: inv.externalID(), PayURL: page}, nil
}

// Status: an invoice a verified purchase has paid is paid, any other is pending. Tribute's link never
// ends, so an invoice is never canceled here: the panel expires it.
func (t *tribute) Status(ctx context.Context, c *provider.Call, externalID string) (provider.Status, error) {
	inv, ok := invoiceOf(externalID)
	if !ok {
		return provider.Status{}, provider.BadRequest("external_id is not a Tribute invoice")
	}
	own, payer, err := book{c.KV}.asked(ctx, inv, t.lost)
	switch {
	case err != nil:
		return provider.Status{}, err
	case payer != nil:
		if payer.payment != inv.payment {
			c.Log.Warn("a purchase of an invoice the panel has not got pays another", "purchase_id", payer.Purchase, "product_id", inv.product)
		}
		return paid(ctx, c, inv, payer.entry)
	}
	e := own.entry
	if e.Currency == "" {
		if e, err = learn(ctx, c, inv, own.version); err != nil {
			return provider.Status{}, err
		}
	}
	return provider.Status{Status: provider.StatusPending, Amount: provider.Money{Minor: e.Amount, Currency: e.Currency}}, nil
}

// lost tells a purchase whose invoice the panel has not got: the buyer left while it was being made, or the
// panel went down. It asks about an invoice as soon as a notification names it, and about every open one
// within the warmup of the adapter.
func (t *tribute) lost(s slot) bool {
	now := time.Now()
	return now.After(t.warmUntil) && s.ends.Sub(now) <= bookTTL-warmup
}

// learn puts into the book an invoice it does not have, one of the adapter of protocol v1, or the price
// of one it has without. The invoice stays pending when Tribute does not give the price: an error would
// keep the panel from its other invoices, of which the adapter is to learn too.
func learn(ctx context.Context, c *provider.Call, inv invoice, version int64) (entry, error) {
	var e entry
	p, err := readProduct(ctx, c, inv.product)
	if err == nil {
		e = p.unpaid()
	} else {
		c.Log.Warn("the price of an open invoice is not known yet", "product_id", inv.product, "reason", err)
	}
	if err == nil || version == 0 {
		// Another version is there when a purchase has just paid it. The panel asks again after that.
		if err := (book{c.KV}).write(ctx, inv, e, version); err != nil && !errors.Is(err, kv.ErrConflict) {
			return entry{}, err
		}
	}
	if e.Currency == "" {
		e.Currency = anyCurrency
	}
	return e, nil
}

// paid is a paid invoice, at the price its product has at Tribute now, or had when the invoice was made
// if the product is gone.
func paid(ctx context.Context, c *provider.Call, inv invoice, e entry) (provider.Status, error) {
	p, err := readProduct(ctx, c, inv.product)
	var refused *provider.Error
	switch {
	case err == nil:
		e = p.unpaid()
	case !errors.As(err, &refused) || refused.Code != provider.CodeNotFound:
		return provider.Status{}, err
	case e.Currency == "":
		return provider.Status{}, provider.Refused("tribute_product_gone",
			fmt.Sprintf("Tribute no longer has product %d, which paid this invoice: settle it in the dashboard", inv.product))
	}
	return provider.Status{Status: provider.StatusPaid, Amount: provider.Money{Minor: e.Amount, Currency: e.Currency}}, nil
}

// Webhook checks the signature and gives a purchase to the open invoice of its buyer for its product.
// Every other event is ignored.
func (t *tribute) Webhook(ctx context.Context, c *provider.Call, n provider.Notification) (string, error) {
	genuine, err := c.Verify(ctx, apiKey, provider.HMACSHA256, strings.TrimSpace(n.Header.Get("Trbt-Signature")), n.Body)
	if err != nil {
		return "", err
	}
	if !genuine {
		return "", provider.BadRequest("the signature does not match the API key")
	}
	p, ok, err := purchaseOf(n.Body)
	if err != nil || !ok || p.buyer <= 0 {
		return "", err
	}
	inv, found, err := t.settle(ctx, c, p)
	if err != nil {
		return "", err
	}
	if found {
		return inv.externalID(), nil
	}
	return "", t.unmatched(c, p)
}

// settle gives p to its invoice, one delivery of p at a time. Beside each other two would see the
// invoices at different moments, and one opened in between would be paid by the same purchase as the
// invoice before it.
func (t *tribute) settle(ctx context.Context, c *provider.Call, p purchase) (invoice, bool, error) {
	if _, busy := t.inHand.LoadOrStore(p.id, struct{}{}); busy {
		return invoice{}, false, provider.ProviderUnavailable("the same purchase is in hand: Tribute sends it again")
	}
	defer t.inHand.Delete(p.id)
	return book{c.KV}.pay(ctx, p)
}

// unmatched is a purchase no open invoice waits for.
func (t *tribute) unmatched(c *provider.Call, p purchase) error {
	if ids := named(c.Settings); ids != nil && !ids[p.product] {
		return nil // sold beside the panel
	}
	if time.Now().Before(t.warmUntil) {
		return provider.ProviderUnavailable("the purchase matches no invoice the adapter knows of yet: it started lately, " +
			"and Tribute sends the purchase again")
	}
	c.Log.Warn("a purchase matches no open invoice of its buyer", "purchase_id", p.id, "product_id", p.product)
	return nil
}
