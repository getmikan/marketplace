package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/kv"

	"github.com/getmikan/marketplace/addons/internal/provider"
)

const (
	// bookTTL is the day the panel keeps an unpaid invoice open, and 25 hours more for a buyer who pays
	// late and for the notifications Tribute sends again.
	bookTTL = 49 * time.Hour
	// payAttempts is how often a purchase looks for its invoice, and an invoice for its purchase, while
	// others take them.
	payAttempts = 5
)

// invoice is what an external id names.
type invoice struct {
	product int64 // the Tribute product it is paid with
	buyer   int64 // the buyer's Telegram id
	payment int64 // the panel's payment
}

// externalIDs are the ids of this adapter: <product id>.<buyer's Telegram id>.<payment id>.
var externalIDs = regexp.MustCompile(`^([0-9]{1,18})\.([0-9]{1,18})\.([0-9]{1,18})$`)

// invoiceOf reads an external id this adapter gave.
func invoiceOf(externalID string) (invoice, bool) {
	m := externalIDs.FindStringSubmatch(externalID)
	if m == nil {
		return invoice{}, false
	}
	var n [3]int64
	for i := range n {
		v, err := strconv.ParseInt(m[i+1], 10, 64)
		if err != nil || v <= 0 {
			return invoice{}, false
		}
		n[i] = v
	}
	return invoice{product: n[0], buyer: n[1], payment: n[2]}, true
}

func (i invoice) externalID() string { return fmt.Sprintf("%d.%d.%d", i.product, i.buyer, i.payment) }

// shelf starts the keys of the invoices one purchase may pay.
func shelf(buyer, product int64) string { return fmt.Sprintf("inv/%d/%d/", buyer, product) }

// key has the payment in as many digits as an int64 may take, so the store lists a shelf from the oldest.
func (i invoice) key() string { return shelf(i.buyer, i.product) + fmt.Sprintf("%019d", i.payment) }

// entry is an invoice as the book has it.
type entry struct {
	Amount   int64  `json:"amount"`   // the price of the product in hundredths, once known
	Currency string `json:"currency"` // "" while the price is not known
	Purchase int64  `json:"purchase"` // Tribute's id of the purchase given to it, 0 while none is
	// Pays is the payment the panel was told the purchase pays, 0 until it asks. It is another than the
	// invoice's own if the panel never got this invoice.
	Pays int64 `json:"pays,omitempty"`
}

// slot is an invoice as the store has it.
type slot struct {
	invoice
	entry
	version int64 // 0 for one the store does not have
	ends    time.Time
}

// paid is the invoice the purchase of s pays.
func (s slot) paid() invoice {
	inv := s.invoice
	if s.Pays != 0 {
		inv.payment = s.Pays
	}
	return inv
}

// book is what the adapter knows of Tribute's side. Tribute has no invoices and no call that reads a
// purchase back: its signed notification is the only word of one. So the store of the installation keeps
// each invoice with the purchase that paid it, in one value: no crash can part the two.
type book struct{ store kv.Store }

// open records an invoice made now. The one of a request the panel repeats is there already.
func (b book) open(ctx context.Context, inv invoice, e entry) error {
	if err := b.write(ctx, inv, e, 0); !errors.Is(err, kv.ErrConflict) {
		return err
	}
	return nil
}

// slots are the invoices of a buyer for a product, from the oldest.
func (b book) slots(ctx context.Context, buyer, product int64) ([]slot, error) {
	var all []slot
	prefix := shelf(buyer, product)
	for stored, err := range b.store.All(ctx, prefix) {
		if err != nil {
			return nil, err
		}
		var e entry
		payment, err := strconv.ParseInt(strings.TrimPrefix(stored.Key, prefix), 10, 64)
		if err != nil || json.Unmarshal(stored.Value, &e) != nil {
			// The key is left out: it has the buyer in it.
			return nil, errors.New("an invoice in the store is not of the book's form")
		}
		all = append(all, slot{invoice{product: product, buyer: buyer, payment: payment}, e, stored.Version, stored.ExpiresAt})
	}
	return all, nil
}

// write puts e over the version the caller has seen, 0 for none; kv.ErrConflict when there is another.
func (b book) write(ctx context.Context, inv invoice, e entry, seen int64) error {
	raw, err := json.Marshal(e)
	if err != nil {
		return err
	}
	expected := kv.IfAbsent()
	if seen > 0 {
		expected = kv.IfVersion(seen)
	}
	return b.store.Put(ctx, inv.key(), raw, kv.TTL(bookTTL), expected)
}

// pay gives a purchase to an invoice: the one it pays already, else the newest of its buyer for its
// product that has none. false: there is none.
func (b book) pay(ctx context.Context, p purchase) (invoice, bool, error) {
	for range payAttempts {
		slots, err := b.slots(ctx, p.buyer, p.product)
		if err != nil {
			return invoice{}, false, err
		}
		if i := slices.IndexFunc(slots, func(s slot) bool { return s.Purchase == p.id }); i >= 0 {
			return slots[i].paid(), true, nil
		}
		s := newestUnpaid(slots)
		if s == nil {
			return invoice{}, false, nil
		}
		s.Purchase = p.id
		if err := b.write(ctx, s.invoice, s.entry, s.version); !errors.Is(err, kv.ErrConflict) {
			return s.invoice, err == nil, err
		}
	}
	return invoice{}, false, errContended
}

// errContended: Tribute sends the purchase again, and the panel asks again.
var errContended = provider.ProviderUnavailable("the invoices of the buyer keep changing")

// newestUnpaid is the invoice a new purchase pays, nil for none.
func newestUnpaid(slots []slot) *slot {
	for i := range slices.Backward(slots) {
		paid := func(s slot) bool { return s.Pays == slots[i].payment }
		if slots[i].Purchase == 0 && !slices.ContainsFunc(slots, paid) {
			return &slots[i]
		}
	}
	return nil
}

// asked is what the book has of an invoice the panel asks about, and the slot with the purchase that pays
// it, nil while none does. The store has it by then that the purchase pays this invoice and no other. lost
// tells a purchase of an invoice the panel has not got.
func (b book) asked(ctx context.Context, inv invoice, lost func(slot) bool) (own slot, payer *slot, err error) {
	for range payAttempts {
		slots, err := b.slots(ctx, inv.buyer, inv.product)
		if err != nil {
			return slot{}, nil, err
		}
		own = slot{invoice: inv}
		if i := slices.IndexFunc(slots, func(s slot) bool { return s.payment == inv.payment }); i >= 0 {
			own = slots[i]
		}
		payer = payerOf(own, slots, lost)
		if payer == nil || payer.Pays != 0 {
			return own, payer, nil
		}
		payer.Pays = inv.payment
		if err := b.write(ctx, payer.invoice, payer.entry, payer.version); !errors.Is(err, kv.ErrConflict) {
			return own, payer, err
		}
	}
	return slot{}, nil, errContended
}

// payerOf is the slot with the purchase that pays own: the one the panel was told of, else its own, else
// one at the same price that is lost.
func payerOf(own slot, slots []slot, lost func(slot) bool) *slot {
	for _, pays := range []func(slot) bool{
		func(s slot) bool { return s.Pays == own.payment },
		func(s slot) bool { return s.Pays == 0 && s.payment == own.payment },
		func(s slot) bool {
			return s.Pays == 0 && own.Currency != "" && s.Currency == own.Currency && s.Amount == own.Amount && lost(s)
		},
	} {
		if i := slices.IndexFunc(slots, func(s slot) bool { return s.Purchase != 0 && pays(s) }); i >= 0 {
			return &slots[i]
		}
	}
	return nil
}
