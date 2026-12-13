package main

import (
	"strconv"
	"sync"
	"time"
)

// The adapter's memory of Tribute's side. Tribute has no invoices and no call that reads a
// purchase back: what pays an invoice is a purchase of its product by its buyer, and the
// only word of a purchase is Tribute's signed notification. So the adapter keeps, in memory
// and nowhere else:
//
//   - the invoices: the ones it made, and the ones the panel asked about. The panel asks
//     about every open invoice at least every ten minutes, and an external id names the
//     product, the buyer and the payment, so a restarted adapter learns of them again;
//   - the purchases that paid them, by Tribute's purchase id, so a notification Tribute
//     sends again pays the same invoice and no other.
//
// An invoice nobody made or asked about for keep is forgotten with its purchase: the panel
// expires an unpaid invoice after a day, and asks no more about a paid one. No setting is
// kept here.

const (
	keep       = 25 * time.Hour
	maxEntries = 20000
)

// invoice is what an external id names.
type invoice struct {
	product int64 // the Tribute product it is paid with
	tg      int64 // the buyer's Telegram user id
	payment int64 // the panel's payment
}

func (i invoice) ext() string {
	return strconv.FormatInt(i.product, 10) + "." + strconv.FormatInt(i.tg, 10) + "." + strconv.FormatInt(i.payment, 10)
}

// entry is an invoice as the adapter knows it.
type entry struct {
	invoice
	amount   int64     // the product's price in minor units, once known
	currency string    // "" while the price is not known
	purchase int64     // the purchase that paid it, 0 while none did
	seen     time.Time // when it was last made or asked about
}

type book struct {
	mu        sync.Mutex
	now       func() time.Time
	invoices  map[string]*entry // by external id
	purchases map[int64]string  // Tribute's purchase id → the external id it paid
	pruned    time.Time
}

func newBook(now func() time.Time) *book {
	return &book{now: now, invoices: map[string]*entry{}, purchases: map[int64]string{}}
}

// open records an invoice made now, with its product's price.
func (b *book) open(inv invoice, amount int64, currency string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	e := b.get(inv)
	e.amount, e.currency = amount, currency
}

// learn is what the adapter knows of an invoice the panel asks about, learning of it if it
// is new.
func (b *book) learn(inv invoice) entry {
	b.mu.Lock()
	defer b.mu.Unlock()
	return *b.get(inv)
}

// price sets the price of an invoice learned again, once.
func (b *book) price(inv invoice, amount int64, currency string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if e := b.invoices[inv.ext()]; e != nil && e.currency == "" {
		e.amount, e.currency = amount, currency
	}
}

// pay gives a purchase to an invoice: the one it was given before, else the newest invoice
// of its buyer for its product that no purchase paid yet. false: there is none.
func (b *book) pay(purchase, tg, product int64) (string, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.prune(b.now())
	if ext, ok := b.purchases[purchase]; ok {
		return ext, true
	}
	var best *entry
	for _, e := range b.invoices {
		if e.tg == tg && e.product == product && e.purchase == 0 && (best == nil || e.payment > best.payment) {
			best = e
		}
	}
	if best == nil {
		return "", false
	}
	best.purchase = purchase
	b.purchases[purchase] = best.ext()
	return best.ext(), true
}

// get is the entry of inv, seen now; a new one is made. The caller holds the lock.
func (b *book) get(inv invoice) *entry {
	now := b.now()
	b.prune(now)
	e := b.invoices[inv.ext()]
	if e == nil {
		e = &entry{invoice: inv}
		b.invoices[inv.ext()] = e
	}
	e.seen = now
	return e
}

// prune forgets, at most once a minute, the invoices not seen for keep, and the least lately
// seen ones past maxEntries whenever there are that many. The caller holds the lock.
func (b *book) prune(now time.Time) {
	if now.Sub(b.pruned) < time.Minute && len(b.invoices) < maxEntries {
		return
	}
	b.pruned = now
	for ext, e := range b.invoices {
		if now.Sub(e.seen) > keep {
			b.drop(ext, e)
		}
	}
	for len(b.invoices) >= maxEntries {
		var oldest string
		for ext, e := range b.invoices {
			if oldest == "" || e.seen.Before(b.invoices[oldest].seen) {
				oldest = ext
			}
		}
		b.drop(oldest, b.invoices[oldest])
	}
}

func (b *book) drop(ext string, e *entry) {
	delete(b.invoices, ext)
	if e.purchase != 0 {
		delete(b.purchases, e.purchase)
	}
}
