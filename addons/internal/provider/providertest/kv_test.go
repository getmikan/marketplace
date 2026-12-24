package providertest

import (
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	addon "github.com/Miroshka000/mikan/sdk/addon-go"
	"github.com/Miroshka000/mikan/sdk/addon-go/api"
	"github.com/Miroshka000/mikan/sdk/addon-go/kv"
)

// inAdapter runs f within a handler, once.
func inAdapter(t *testing.T, p *Panel, f func(*addon.Ctx) error) {
	t.Helper()
	stop := p.Start(adapterOf(func(ctx *addon.Ctx, _ *addon.Item) (any, error) { return struct{}{}, f(ctx) }))
	defer stop()
	if _, err := p.Notify(t.Context(), Notification{}); err != nil {
		t.Error(err, p.Journal())
	}
}

// TestKV: what the book of an adapter stands on. The store outlives the adapter that wrote it.
func TestKV(t *testing.T) {
	p := yookassa(t, nil)
	inAdapter(t, p, func(ctx *addon.Ctx) error {
		if err := ctx.KV.Put(ctx, "inv/7/1/2", []byte(`{"n": 1}`), kv.IfAbsent(), kv.TTL(time.Hour)); err != nil {
			return err
		}
		if err := ctx.KV.Put(ctx, "inv/7/1/2", []byte(`{}`), kv.IfAbsent()); !errors.Is(err, kv.ErrConflict) {
			return fmt.Errorf("a second IfAbsent: %w", err)
		}
		for _, key := range []string{"inv/7/1/10", "inv/7/1/1", "inv/70/1/1", "other"} {
			if err := ctx.KV.Put(ctx, key, []byte("not JSON")); err != nil {
				return err
			}
		}
		return nil
	})
	inAdapter(t, p, func(ctx *addon.Ctx) error {
		var keys []string
		for e, err := range ctx.KV.All(ctx, "inv/7/") {
			if err != nil {
				return err
			}
			keys = append(keys, e.Key+" "+string(e.Value))
		}
		if want := []string{"inv/7/1/1 not JSON", "inv/7/1/10 not JSON", `inv/7/1/2 {"n":1}`}; !slices.Equal(keys, want) {
			return fmt.Errorf("the list is %q", keys)
		}
		e, err := ctx.KV.Get(ctx, "inv/7/1/2")
		if err != nil || e.Version != 1 || string(e.Value) != `{"n": 1}` {
			return fmt.Errorf("the value is %+v, %w", e, err)
		}
		if err := ctx.KV.Put(ctx, e.Key, []byte("2"), kv.IfVersion(e.Version), kv.TTL(time.Hour)); err != nil {
			return err
		}
		if err := ctx.KV.Put(ctx, e.Key, []byte("3"), kv.IfVersion(e.Version)); !errors.Is(err, kv.ErrConflict) {
			return fmt.Errorf("a write over a version that is gone: %w", err)
		}
		if err := ctx.KV.Put(ctx, e.Key, []byte("3"), kv.IfVersion(0)); !errors.Is(err, kv.ErrConflict) {
			return fmt.Errorf("a write over the version 0, which is none: %w", err)
		}
		return nil
	})
	if value, expires, ok := p.KV().Value("inv/7/1/2"); !ok || string(value) != "2" || time.Until(expires) > time.Hour {
		t.Errorf("the test sees %q until %v", value, expires)
	}
	p.Advance(time.Hour)
	if _, _, ok := p.KV().Value("inv/7/1/2"); ok || len(p.KV().Keys("inv/7/")) != 2 {
		t.Error("a value outlives its time")
	}
	p.KV().Limit(400)
	inAdapter(t, p, func(ctx *addon.Ctx) error {
		var refused *api.Error
		if err := ctx.KV.Put(ctx, "new", make([]byte, 100)); !errors.As(err, &refused) || refused.Code != "kv_quota_exceeded" {
			return fmt.Errorf("past the quota: %w", err)
		}
		if err := ctx.KV.Delete(ctx, "other"); err != nil {
			return err
		}
		_, err := ctx.KV.Get(ctx, "other")
		if !errors.Is(err, kv.ErrNotFound) {
			return fmt.Errorf("a key that is gone: %w", err)
		}
		return nil
	})
}
