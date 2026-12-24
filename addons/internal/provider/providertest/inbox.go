package providertest

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"
)

const (
	lanePayments = "payments"
	laneControl  = "control"

	kindSettingsChanged = "settings.changed"

	// liveFor is how long after its last poll an adapter still counts as there.
	liveFor = 5 * time.Second
	// controlDeadline is how long an item of the lane control waits.
	controlDeadline = 30 * time.Second
)

// The codes the panel itself gives a payment (points.yaml, payment.provider: errors).
const (
	codeUnavailable  = "addon_unavailable"
	codeTimeout      = "addon_timeout"
	codeBadAnswer    = "adapter_bad_answer"
	codeCheckoutHost = "checkout_host_denied"
)

// Failure is an item that came to no result: the adapter's error, or the panel's word on an answer it
// did not get or does not take.
type Failure struct {
	Code  string
	Retry bool
	// Reason is the panel's; an adapter keeps its own in its journal.
	Reason error
}

func (f *Failure) Error() string {
	if f.Reason == nil {
		return fmt.Sprintf("%s (retry: %t)", f.Code, f.Retry)
	}
	return fmt.Sprintf("%s (retry: %t): %v", f.Code, f.Retry, f.Reason)
}

func (f *Failure) Unwrap() error { return f.Reason }

func (c *contract) panelFailure(code string, reason error) *Failure {
	return &Failure{Code: code, Retry: c.point.Errors[code].Retry, Reason: reason}
}

// Do puts an item of kind, such as payment.status, into the lane and waits for the answer. The panel
// adds settings and secrets to body; the other fields are the caller's, in the form of the contract.
// The result is of the contract's form too. The error is a *Failure, or of ctx.
func (p *Panel) Do(ctx context.Context, kind string, body any) (json.RawMessage, error) {
	p.mu.Lock()
	saved := p.saved.clone()
	p.mu.Unlock()
	return p.do(ctx, kind, body, saved, false)
}

// Check asks the adapter by payment.check for values the admin is about to save: settings stand in the
// item, and net/fetch takes the secrets by the item's id. Nothing is saved.
func (p *Panel) Check(ctx context.Context, settings map[string]any, secrets map[string]string) (json.RawMessage, error) {
	p.mu.Lock()
	draft := p.saved.clone()
	draft.settings = maps.Clone(settings)
	if draft.secrets == nil {
		draft.secrets = map[string]string{}
	}
	for name, value := range secrets {
		draft.secrets[name] = value
		delete(draft.reenter, name)
	}
	p.remember(draft)
	p.mu.Unlock()
	return p.do(ctx, kindCheck, nil, draft, true)
}

// Notification is what a provider sent to the panel's address for it.
type Notification struct {
	RemoteIP string
	Header   http.Header
	Body     []byte
}

// Notify hands a notification to the adapter by payment.webhook as the panel does: without the headers
// of the connection, and with the name of the secret in place of a header that has its value. While a
// secret has no value to compare the headers with, the adapter gets no notification: the provider is told
// to send it again.
func (p *Panel) Notify(ctx context.Context, n Notification) (json.RawMessage, error) {
	p.mu.Lock()
	saved := p.saved.clone()
	p.mu.Unlock()
	for _, name := range slices.Sorted(maps.Keys(p.manifest.Secrets)) {
		if p.usable(name, saved) != nil {
			return nil, p.contract.panelFailure(codeUnavailable, fmt.Errorf("a notification waits until the secret %s is entered", name))
		}
	}
	return p.HandOver(ctx, n)
}

// HandOver is Notify whatever has become of the secrets: the notification was in the adapter's hands when
// the panel lost one.
func (p *Panel) HandOver(ctx context.Context, n Notification) (json.RawMessage, error) {
	p.mu.Lock()
	secrets := maps.Clone(p.saved.secrets)
	p.mu.Unlock()
	headers, held := p.passed(n.Header, secrets)
	return p.Do(ctx, kindWebhook, map[string]any{"remote_ip": n.RemoteIP, "headers": headers, "secret_headers": held,
		"body_base64": base64.StdEncoding.EncodeToString(n.Body)})
}

func (p *Panel) passed(given http.Header, secrets map[string]string) (map[string][]string, map[string]string) {
	headers, held := map[string][]string{}, map[string]string{}
	for name, values := range given {
		name = http.CanonicalHeaderKey(name)
		if p.contract.drops(name) { // whatever is in it
			continue
		}
		for secret, value := range secrets {
			if value != "" && slices.Contains(values, value) {
				held[name] = secret
			}
		}
		if held[name] == "" && !p.takesSecret(name) {
			headers[name] = values
		}
	}
	return headers, held
}

// drops tells a header of the connection or of a proxy, which no adapter gets.
func (c *contract) drops(header string) bool {
	rules := c.point.Webhook.Headers
	return slices.ContainsFunc(rules.Dropped, func(name string) bool { return strings.EqualFold(header, name) }) ||
		slices.ContainsFunc(rules.DroppedPrefixes, func(prefix string) bool {
			return strings.HasPrefix(strings.ToLower(header), strings.ToLower(prefix))
		})
}

// takesSecret tells a header the manifest has a secret in: what came there and is not the value of a
// secret may be the one the admin has yet to enter.
func (p *Panel) takesSecret(header string) bool {
	for _, secret := range p.manifest.Secrets {
		if secret.Inject != nil && strings.EqualFold(header, secret.Inject.Header) {
			return true
		}
	}
	return false
}

func (p *Panel) do(ctx context.Context, kind string, body any, values form, draft bool) (json.RawMessage, error) {
	if !slices.Contains(p.contract.point.Items, kind) {
		return nil, fmt.Errorf("%q is no kind of the lane %s", kind, lanePayments)
	}
	raw, err := itemBody(body, values)
	if err != nil {
		return nil, err
	}
	if err := p.contract.checkBody(kind, raw); err != nil {
		return nil, fmt.Errorf("the panel does not send %s so: %w", kind, err)
	}
	it := &item{lane: lanePayments, kind: kind, body: raw, answered: make(chan answer, 1)}
	if draft {
		it.draft = &values
	}
	wait := time.Duration(p.contract.inbox.Kinds[kind].DeadlineMS.Default) * time.Millisecond
	if at, bounded := ctx.Deadline(); bounded {
		wait = min(wait, time.Until(at))
	}
	if !p.queue.put(it, wait) {
		return nil, p.contract.panelFailure(codeUnavailable, errors.New("no adapter polls the lane"))
	}
	defer p.queue.drop(it)
	deadline := time.NewTimer(wait)
	defer deadline.Stop()
	select {
	case a := <-it.answered:
		return p.resultOf(kind, a)
	case <-deadline.C:
	case <-ctx.Done():
		if !errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return nil, ctx.Err()
		}
	}
	return nil, p.contract.panelFailure(codeTimeout, errors.New("no answer by the deadline"))
}

func (p *Panel) resultOf(kind string, a answer) (json.RawMessage, error) {
	if !a.OK {
		return nil, &Failure{Code: a.Error.Code, Retry: a.Error.Retry}
	}
	if f := p.contract.checkResult(kind, a.Result, p.manifest.Contributes.Payment.CheckoutHosts); f != nil {
		return nil, f
	}
	return a.Result, nil
}

// itemBody is body with the settings and the names of the secrets every item has.
func itemBody(body any, values form) (json.RawMessage, error) {
	raw, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	var object map[string]json.RawMessage
	if err := json.Unmarshal(raw, &object); err != nil {
		return nil, errors.New("the body of an item is no object")
	}
	whole := map[string]any{}
	for name, value := range object {
		whole[name] = value
	}
	whole["secrets"] = values.set()
	whole["settings"] = values.settings
	if values.settings == nil {
		whole["settings"] = map[string]any{}
	}
	return json.Marshal(whole)
}

// answer is the body of an answer to an item.
type answer struct {
	OK     bool            `json:"ok"`
	Result json.RawMessage `json:"result"`
	Error  *struct {
		Code  string `json:"code"`
		Retry bool   `json:"retry"`
	} `json:"error"`
}

type item struct {
	id, lane, kind, lease string // the lease is "" until a poll takes the item
	body                  json.RawMessage
	deadline              time.Time
	answered              chan answer
	draft                 *form // the values net/fetch and /verify take for the item, nil for the saved ones
	checks                int   // of signatures
}

// queue are the items of the lanes and the polls that wait for them.
type queue struct {
	inFlight   int // of the lane payments
	pendingMax int
	code       *regexp.Regexp // of an error

	mu       sync.Mutex
	made     int
	items    []*item
	changed  chan struct{} // closed and replaced when there is something new
	first    chan struct{} // closed by the first poll since an adapter was there last
	pending  int           // polls that wait
	polls    int           // those of them for the lane payments
	lastPoll time.Time
}

func (q *queue) init(c *contract) {
	q.inFlight, q.pendingMax = c.inbox.Lanes[lanePayments].InFlight, c.inbox.Poll.PendingMax
	q.code = regexp.MustCompile(c.inbox.Problems.Code)
	q.changed, q.first = make(chan struct{}), make(chan struct{})
}

// polled is closed once an adapter polls the lane payments.
func (q *queue) polled() <-chan struct{} {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.polls > 0 {
		return q.first
	}
	q.first = make(chan struct{})
	return q.first
}

// hungUp waits until the polls of an adapter that has ended are over on this side as well: one of them
// would take an item meant for the adapter started next.
func (q *queue) hungUp() {
	for end := time.Now().Add(liveFor); time.Now().Before(end); time.Sleep(time.Millisecond) {
		q.mu.Lock()
		pending := q.pending
		q.mu.Unlock()
		if pending == 0 {
			return
		}
	}
}

// put is false when no adapter is there to take the item.
func (q *queue) put(it *item, wait time.Duration) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	if it.lane == lanePayments && q.polls == 0 && time.Since(q.lastPoll) >= liveFor {
		return false
	}
	q.made++
	it.id = fmt.Sprintf("pay_%s_%d", strings.TrimPrefix(it.kind, "payment."), q.made)
	it.deadline = time.Now().Add(wait)
	q.items = append(q.items, it)
	q.wake()
	return true
}

// tell puts an item of the lane control, of which nobody waits for the answer.
func (q *queue) tell(kind string, body any) {
	raw, err := json.Marshal(body)
	if err != nil {
		panic("providertest: " + err.Error()) // of values this package makes
	}
	q.put(&item{lane: laneControl, kind: kind, body: raw, answered: make(chan answer, 1)}, controlDeadline)
}

func (q *queue) drop(it *item) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.items = slices.DeleteFunc(q.items, func(other *item) bool { return other == it })
	q.wake()
}

// wake has the polls look again. The caller holds mu.
func (q *queue) wake() {
	close(q.changed)
	q.changed = make(chan struct{})
}

// take leases up to most items of lanes, those of the lane control first.
func (q *queue) take(lanes []string, most int) ([]*item, <-chan struct{}) {
	q.mu.Lock()
	defer q.mu.Unlock()
	now, busy := time.Now(), 0
	for _, it := range q.items {
		if it.lane == lanePayments && it.lease != "" {
			busy++
		}
	}
	var taken []*item
	for _, lane := range []string{laneControl, lanePayments} {
		for _, it := range q.items {
			if it.lane != lane || !slices.Contains(lanes, lane) || it.lease != "" || !now.Before(it.deadline) ||
				len(taken) == most || lane == lanePayments && busy == q.inFlight {
				continue
			}
			it.lease = "l_" + it.id
			taken = append(taken, it)
			if lane == lanePayments {
				busy++
			}
		}
	}
	return taken, q.changed
}

// find is the item under a lease that is not over, or by the id of one an adapter has in hand.
func (q *queue) find(is func(*item) bool) *item {
	q.mu.Lock()
	defer q.mu.Unlock()
	i := slices.IndexFunc(q.items, func(it *item) bool { return it.lease != "" && is(it) && time.Now().Before(it.deadline) })
	if i < 0 {
		return nil
	}
	return q.items[i]
}

func (q *queue) inHand(id string) *item { return q.find(func(it *item) bool { return it.id == id }) }

// useForCheck counts a check of a signature on the notification id, at most limit of them.
func (q *queue) useForCheck(id string, limit int) bool {
	it := q.inHand(id)
	if it == nil || it.kind != kindWebhook {
		return false
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	if it.checks == limit {
		return false
	}
	it.checks++
	return true
}

func (p *Panel) inbox(r *http.Request, path string, body []byte) reply {
	if r.Method != http.MethodPost {
		return reply{status: http.StatusMethodNotAllowed}
	}
	if path == "poll" {
		return p.poll(r, body)
	}
	lease, what, _ := strings.Cut(path, "/")
	it := p.queue.find(func(it *item) bool { return it.lease == lease })
	if it == nil {
		return refuse(addonauth.CodeLeaseUnknown, "").reply()
	}
	if what == "extend" {
		return refuse(addonauth.CodeLeaseNotExtendable, "").reply()
	}
	var a answer
	if err := json.Unmarshal(body, &a); err != nil {
		return misformed("body", "json").reply()
	}
	if !a.OK && (a.Error == nil || !p.queue.code.MatchString(a.Error.Code)) {
		return refuse(addonauth.CodeProblemsInvalid, "/error/code").reply()
	}
	p.queue.drop(it)
	select {
	case it.answered <- a:
	default: // answered already, by a request that was in flight beside this one
	}
	return reply{status: http.StatusNoContent}
}

func (p *Panel) poll(r *http.Request, body []byte) reply {
	var asked struct {
		Lanes  []string `json:"lanes"`
		Max    int      `json:"max"`
		WaitMS int64    `json:"wait_ms"`
	}
	if err := json.Unmarshal(body, &asked); err != nil || asked.Max < 1 || asked.WaitMS < 0 || asked.WaitMS > pollWait.Milliseconds() {
		return misformed("body", "range").reply()
	}
	leave, ok := p.queue.enter(slices.Contains(asked.Lanes, lanePayments))
	if !ok {
		out := refuse(addonauth.CodeRateLimited, "pending_polls")
		out.retryAfter = 1
		return out.reply()
	}
	defer leave()
	over := time.NewTimer(time.Duration(asked.WaitMS) * time.Millisecond)
	defer over.Stop()
	for {
		taken, changed := p.queue.take(asked.Lanes, asked.Max)
		if len(taken) > 0 {
			return itemsReply(taken)
		}
		select {
		case <-changed:
		case <-over.C:
			return itemsReply(nil)
		case <-r.Context().Done():
			return itemsReply(nil)
		case <-p.closed:
			return itemsReply(nil)
		}
	}
}

// enter counts a poll in until leave; false: as many as an installation may have wait already.
func (q *queue) enter(payments bool) (leave func(), ok bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.pending == q.pendingMax {
		return nil, false
	}
	q.pending++
	if payments {
		if q.polls++; q.polls == 1 {
			select {
			case <-q.first:
			default:
				close(q.first)
			}
		}
	}
	return func() {
		q.mu.Lock()
		defer q.mu.Unlock()
		q.pending--
		if payments {
			q.polls--
			q.lastPoll = time.Now()
		}
	}, true
}

func itemsReply(taken []*item) reply {
	items := []any{}
	for _, it := range taken {
		items = append(items, map[string]any{"id": it.id, "lease": it.lease, "lane": it.lane, "kind": it.kind,
			"deadline_ms": max(time.Until(it.deadline).Milliseconds(), 1), "body": it.body})
	}
	return jsonReply(http.StatusOK, map[string]any{"items": items})
}
