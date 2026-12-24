package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	addon "github.com/Miroshka000/mikan/sdk/addon-go"

	"github.com/getmikan/marketplace/addons/internal/provider"
	"github.com/getmikan/marketplace/addons/internal/provider/providertest"
)

// The book outlives the adapter: an invoice and the purchase that paid it are both there after a restart,
// and a notification whose answer was lost pays the same invoice again, not the one beside it.
func TestRestart(t *testing.T) {
	s := newStand(t, nil)
	stop := s.Start(runWarm)
	older, newer := s.invoice(10, buyer, 19900), s.invoice(11, buyer, 19900)
	stop()
	stop = s.Start(runWarm)
	s.want("a purchase of an invoice made before", s.buy(11, 100, buyer), paidBy(newer))
	stop()
	s.Start(runWarm)
	s.want("the purchase told again", s.buy(11, 100, buyer), paidBy(newer))
	s.want("the invoice it paid", s.status(newer), inStatus("paid", 19900))
	s.want("the invoice beside it", s.status(older), inStatus("pending", 19900))
	s.want("another purchase", s.buy(11, 101, buyer), paidBy(older))
	s.want("a purchase of nothing", s.buy(11, 102, buyer), ignored)
}

// Purchases told at once take an invoice each, whatever the store refuses them on the way.
func TestPurchasesAtOnce(t *testing.T) {
	s := newStand(t, nil)
	s.Start(runWarm)
	var want, got []string
	for payment := range int64(payAttempts) {
		want = append(want, paidBy(s.invoice(payment+1, buyer, 19900)))
	}
	var mu sync.Mutex
	var told sync.WaitGroup
	for id := range int64(payAttempts) {
		told.Go(func() {
			answer := s.buy(11, id+1, buyer)
			mu.Lock()
			defer mu.Unlock()
			got = append(got, answer)
		})
	}
	told.Wait()
	slices.Sort(got)
	if !slices.Equal(got, want) {
		t.Errorf("the purchases paid %q, want %q", got, want)
	}
}

// Two deliveries of one purchase pay one invoice, though one more is opened between them.
func TestDeliveriesAtOnce(t *testing.T) {
	s, adapter := newStand(t, nil), newTribute(time.Now().Add(-warmup))
	s.Start(func(ctx context.Context, opts ...addon.Option) error {
		return provider.Run(ctx, manifestJSON, func(provider.Deps) provider.Provider { return adapter }, opts...)
	})
	s.invoice(10, buyer, 19900)
	newer := s.invoice(11, buyer, 19900)
	var told sync.WaitGroup
	for range 4 {
		told.Go(func() {
			if got := s.buy(11, 100, buyer); got != paidBy(newer) && got != unavailable {
				t.Errorf("one of four deliveries: %s", got)
			}
		})
	}
	told.Wait()
	s.want("the invoice beside it", s.status("11.7012345678.10"), inStatus("pending", 19900))

	adapter.inHand.Store(int64(101), struct{}{})
	s.want("a delivery beside another", s.buy(11, 101, buyer), unavailable)
	adapter.inHand.Delete(int64(101))
	s.want("the next one", s.buy(11, 101, buyer), paidBy("11.7012345678.10"))
}

// An invoice of the v1 adapter is in no book. The panel asks about it, and that puts it there, whether
// Tribute gives its price or not.
func TestInvoiceOfV1(t *testing.T) {
	const ext = "11.7012345678.4217"
	s := newStand(t, nil)
	s.Start(run)
	s.want("a purchase before the panel asks", s.buy(11, 100, buyer), unavailable)
	s.account.remove(11)
	s.want("the invoice of a product that is gone", s.status(ext), inStatus("pending", 0))
	s.account.set(digital(11, 19900))
	s.want("the invoice", s.status(ext), inStatus("pending", 19900))
	s.want("the purchase told again", s.buy(11, 100, buyer), paidBy(ext))
	s.account.remove(11)
	s.want("the paid invoice of a product that is gone", s.status(ext), inStatus("paid", 19900))
}

// A buyer paid for an invoice that was opened while its product was named.
func TestProductNoLongerNamed(t *testing.T) {
	s := newStand(t, map[string]any{"products": "11"})
	s.Start(runWarm)
	ext := s.invoice(4217, buyer, 19900)
	s.Save(map[string]any{"products": "13"}, map[string]string{apiKey: key})
	s.want("the purchase", s.buy(11, 100, buyer), paidBy(ext))
}

// An invoice is kept for 49 hours. Asking about it is no write: the panel asks more than a hundred times.
func TestBookKeepsAnInvoice(t *testing.T) {
	const kept = "inv/7012345678/11/0000000000000004217"
	s := newStand(t, nil)
	s.Start(runWarm)
	ext := s.invoice(4217, buyer, 19900)
	if keys := s.KV().Keys(""); !slices.Equal(keys, []string{kept}) {
		t.Fatalf("the store has %q", keys)
	}
	value, ends, _ := s.KV().Value(kept)
	if want := `{"amount":19900,"currency":"RUB","purchase":0}`; string(value) != want {
		t.Errorf("the store has %s, want %s", value, want)
	}
	if left := time.Until(ends); left > bookTTL || left < bookTTL-time.Minute {
		t.Errorf("the invoice is kept for %s", left)
	}
	s.Advance(24 * time.Hour)
	s.status(ext)
	s.invoice(4217, buyer, 19900)
	if _, now, _ := s.KV().Value(kept); !now.Equal(ends) {
		t.Errorf("the invoice is kept until %s, and was until %s", now, ends)
	}
	s.Advance(24 * time.Hour)
	s.want("a purchase two days late", s.buy(11, 100, buyer), paidBy(ext))
	s.Advance(bookTTL)
	s.want("a purchase of a forgotten invoice", s.buy(11, 101, buyer), ignored)
}

// A store without room takes no purchase, and Tribute sends it until there is some.
func TestStoreIsFull(t *testing.T) {
	s := newStand(t, nil)
	s.Start(runWarm)
	ext := s.invoice(4217, buyer, 19900)
	s.KV().Limit(1)
	s.want("a purchase", s.buy(11, 100, buyer), unavailable)
	s.want("an invoice", outcome(s.Do(t.Context(), "payment.invoice", order(4218, buyer, 19900))), unavailable)
	s.KV().Limit(0)
	s.want("the purchase told again", s.buy(11, 100, buyer), paidBy(ext))
}

// A purchase touches its own buyer's invoices of its own product, however alike the numbers are.
func TestInvoicesOfOthers(t *testing.T) {
	s := newStand(t, nil)
	s.account.set(digital(1, 19900))
	s.Start(runWarm)
	s.account.remove(11)
	mine := s.invoice(5, 70, 19900)
	s.invoice(6, 701, 19900)
	s.invoice(7, 7, 19900)
	s.account.set(digital(11, 9900))
	s.invoice(8, 70, 9900)
	s.want("the purchase", s.buy(1, 100, 70), paidBy(mine))
	s.want("one more", s.buy(1, 101, 70), ignored)
	for _, key := range s.KV().Keys("") {
		value, _, _ := s.KV().Value(key)
		if paid := !strings.HasSuffix(string(value), `"purchase":0}`); paid != (key == fmt.Sprintf("inv/70/1/%019d", 5)) {
			t.Errorf("%s has %s", key, value)
		}
	}
}

// leaveInvoice asks for the invoice of a payment and stops waiting before the adapter has made it, as the
// panel does when the buyer closes the Mini App. The adapter is not told, and has it in the book.
func (s *stand) leaveInvoice(payment int64) {
	s.t.Helper()
	ctx, leave := context.WithCancel(s.t.Context())
	s.account.answer(func(w http.ResponseWriter, r *http.Request) {
		leave()
		s.account.answer(nil)
		s.account.ServeHTTP(w, r)
	})
	if _, err := s.Do(ctx, "payment.invoice", order(payment, buyer, 19900)); !errors.Is(err, context.Canceled) {
		s.t.Fatalf("the invoice %d nobody waits for: %v", payment, err)
	}
	kept := invoice{product: 11, buyer: buyer, payment: payment}.key()
	for end := time.Now().Add(5 * time.Second); !slices.Contains(s.KV().Keys(""), kept); time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			s.t.Fatalf("the invoice %d is not in the book", payment)
		}
	}
}

// buyAgo is buy that long ago: the end of what the store then has is that much nearer.
func (s *stand) buyAgo(ago time.Duration, product, id, tg int64) string {
	s.Advance(-ago)
	defer s.Advance(ago)
	return s.buy(product, id, tg)
}

// A purchase given to an invoice the panel has not got pays the one the buyer has, and no more than one.
func TestInvoiceThePanelNeverGot(t *testing.T) {
	const lost = "11.7012345678.11"
	s := newStand(t, nil)
	s.Start(runWarm)
	ext := s.invoice(10, buyer, 19900)
	s.leaveInvoice(11)
	s.want("the purchase", s.buyAgo(warmup, 11, 100, buyer), paidBy(lost))
	s.want("the invoice of the buyer", s.status(ext), inStatus("paid", 19900))
	s.want("the invoice of the buyer, asked again", s.status(ext), inStatus("paid", 19900))
	s.want("the invoice nobody has", s.status(lost), inStatus("pending", 19900))
	s.want("the purchase told again", s.buy(11, 100, buyer), paidBy(ext))
	s.want("another purchase", s.buy(11, 101, buyer), ignored)
}

// A purchase stays with its own invoice once the panel has asked about that one, and while it may yet ask;
// one at another price never pays for this.
func TestPurchaseStaysWithItsInvoice(t *testing.T) {
	for name, c := range map[string]struct {
		run    providertest.Run
		ago    time.Duration
		amount int64
		asked  bool
	}{
		"asked about":             {runWarm, warmup, 19900, true},
		"made just now":           {runWarm, time.Minute, 19900, false},
		"the adapter has started": {run, warmup, 19900, false},
		"at another price":        {runWarm, warmup, 9900, false},
	} {
		t.Run(name, func(t *testing.T) {
			s := newStand(t, nil)
			s.Start(c.run)
			older := s.invoice(10, buyer, 19900)
			s.account.set(digital(11, c.amount))
			newer := s.invoice(11, buyer, c.amount)
			s.want("the purchase", s.buyAgo(c.ago, 11, 100, buyer), paidBy(newer))
			if c.asked {
				s.want("the invoice it paid", s.status(newer), inStatus("paid", c.amount))
			}
			s.want("the invoice beside it", s.status(older), inStatus("pending", 19900))
			s.want("the invoice it paid, asked about after that", s.status(newer), inStatus("paid", c.amount))
		})
	}
}
