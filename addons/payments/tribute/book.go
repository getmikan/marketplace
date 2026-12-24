package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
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
	// payAttempts is how often a purchase looks for its invoice while other purchases take them.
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
	Purchase int64  `json:"purchase"` // Tribute's id of the purchase that paid it, 0 while none did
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

// find gives the entry of an invoice and its version, 0 without one.
func (b book) find(ctx context.Context, inv invoice) (entry, int64, error) {
	stored, err := b.store.Get(ctx, inv.key())
	if errors.Is(err, kv.ErrNotFound) {
		return entry{}, 0, nil
	}
	if err != nil {
		return entry{}, 0, err
	}
	e, err := entryOf(stored)
	return e, stored.Version, err
}

func entryOf(stored kv.Entry) (entry, error) {
	var e entry
	if json.Unmarshal(stored.Value, &e) != nil {
		// The key is left out: it has the buyer in it.
		return entry{}, errors.New("an invoice in the store is not of the book's form")
	}
	return e, nil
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

// slot is an invoice a purchase may pay, as the store has it.
type slot struct {
	invoice
	entry
	version int64
}

// pay gives a purchase to an invoice: the one it has paid already, else the newest of its buyer for its
// product that no purchase has paid. false: there is none.
func (b book) pay(ctx context.Context, p purchase) (invoice, bool, error) {
	for range payAttempts {
		s, err := b.payable(ctx, p)
		if err != nil || s == nil {
			return invoice{}, false, err
		}
		if s.Purchase == p.id {
			return s.invoice, true, nil
		}
		s.Purchase = p.id
		if err := b.write(ctx, s.invoice, s.entry, s.version); !errors.Is(err, kv.ErrConflict) {
			return s.invoice, err == nil, err
		}
	}
	return invoice{}, false, provider.ProviderUnavailable("other purchases keep taking the invoices of the buyer")
}

// payable is the invoice pay speaks of, nil for none.
func (b book) payable(ctx context.Context, p purchase) (*slot, error) {
	var newest *slot
	prefix := shelf(p.buyer, p.product)
	for stored, err := range b.store.All(ctx, prefix) {
		if err != nil {
			return nil, err
		}
		e, err := entryOf(stored)
		if err != nil {
			return nil, err
		}
		payment, err := strconv.ParseInt(strings.TrimPrefix(stored.Key, prefix), 10, 64)
		if err != nil {
			return nil, errors.New("a key of the store is not of the book's form")
		}
		s := &slot{invoice{product: p.product, buyer: p.buyer, payment: payment}, e, stored.Version}
		switch e.Purchase {
		case p.id:
			return s, nil
		case 0:
			newest = s
		}
	}
	return newest, nil
}
