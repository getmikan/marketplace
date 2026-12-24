package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"runtime"
	"strings"
	"time"

	addon "github.com/Miroshka000/mikan/sdk/addon-go"
	"github.com/Miroshka000/mikan/sdk/addon-go/kv"
	"github.com/Miroshka000/mikan/sdk/addon-go/secrets"
)

// Call is one item of the lane as its adapter works on it.
type Call struct {
	Settings Settings
	// KV is the store of the installation, for a provider that cannot be asked about its invoices.
	KV kv.Store
	// Log is the journal. The admin reads it, so no settings go into it and nothing of the buyer: no
	// email, no Telegram id, no description.
	Log *slog.Logger

	secrets    secrets.Refs
	fetches    chan struct{}
	externalID string // the invoice the item is about, for the journal
}

// operation does an item of one kind: body is the item's, and the result is that of the answer.
type operation func(ctx context.Context, c *Call, body []byte) (any, error)

// handler has does take the items of its kind.
func (s *service) handler(does operation) func(*addon.Ctx, *addon.Item) (any, error) {
	return func(ctx *addon.Ctx, it *addon.Item) (any, error) {
		began := time.Now()
		c := &Call{KV: ctx.KV, Log: ctx.Log, secrets: ctx.Secrets, fetches: s.fetches}
		result, failed := c.run(ctx, does, it.Body)
		s.journal(c, failed, time.Since(began))
		if failed != nil {
			return nil, addon.Fail(failed.Code, failed.Retry, failed.reason)
		}
		return result, nil
	}
}

// run does the item. A panic of the adapter fails the item alone.
func (c *Call) run(ctx context.Context, does operation, body []byte) (result any, failed *Error) {
	defer func() {
		if p := recover(); p != nil {
			result, failed = nil, &Error{Code: CodeInternal, Retry: true, reason: panicOf(p)}
		}
	}()
	var item struct {
		Settings Settings `json:"settings"`
	}
	if err := decode(body, &item); err != nil {
		return nil, failureOf(err)
	}
	c.Settings = item.Settings
	result, err := does(ctx, c, body)
	if err != nil {
		return nil, failureOf(err)
	}
	return result, nil
}

// decode reads the body of an item. The error of encoding/json is left out: it may have the value.
func decode(body []byte, into any) error {
	if json.Unmarshal(body, into) != nil {
		return BadRequest("the item is not of the form of its kind")
	}
	return nil
}

// framesShown is how much of the stack of a panic goes into the journal.
const framesShown = 12

// panicOf is a panic for the journal: where it was, and what, unless the adapter's own words may have the
// buyer in them. A stack of runtime/debug has the arguments of the calls, a Telegram id among them.
func panicOf(p any) error {
	what := fmt.Sprintf("a value of type %T", p)
	if fault, ok := p.(runtime.Error); ok {
		what = fault.Error()
	}
	pcs := make([]uintptr, framesShown)
	const helpers = 3 // runtime.Callers, panicOf and the deferred function
	frames := runtime.CallersFrames(pcs[:runtime.Callers(helpers, pcs)])
	var stack strings.Builder
	for {
		f, more := frames.Next()
		fmt.Fprintf(&stack, " < %s:%d", f.Function, f.Line)
		if !more {
			break
		}
	}
	return errors.New("panic: " + what + stack.String())
}

// journal writes a line for each item. What failed and why the SDK writes beside it.
func (s *service) journal(c *Call, failed *Error, took time.Duration) {
	attrs := []any{"ms", took.Milliseconds()}
	// Where a payment is tied to the buyer's account, the id of an invoice may name it: Tribute's does.
	if c.externalID != "" && !s.can(capTelegramBuyer) {
		attrs = append(attrs, "external_id", c.externalID)
	}
	if failed != nil {
		attrs = append(attrs, "code", failed.Code)
	}
	c.Log.Info("the item is answered", attrs...)
}
