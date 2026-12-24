package main

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"math/big"
	"net/http"
	"net/netip"
	"net/url"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/getmikan/marketplace/addons/internal/provider/providertest"
)

// golden is how the goldens of a provider are played against its fake.
type golden struct {
	// arrange brings the fake to where it answers a request as the golden has it, and tells whether
	// there is such a state. There is none for a provider that is down or answers nonsense: that is
	// what the outage of the control port is for.
	arrange func(p *provider, e *providertest.Exchange) bool
	// down are the goldens that need an outage. A golden that is not one of them has to get its
	// answer from the fake itself.
	down *regexp.Regexp
	// loose are the fields that differ whatever the state is.
	loose []string
}

// broken are the answers every provider has goldens of.
const broken = `_http_\d+$|_not_json$|_unreachable$|_no_link$|_http_link$|_odd_|_no_currency$`

var goldens = map[string]golden{
	"cardlink": {arrange: arrangeCardlink, loose: []string{"created_at", "errors"},
		down: regexp.MustCompile(broken + `|check_(ip_denied|merchant_banned|refused)$|invoice_(foreign_shop|invalid_.*|second_link)$|status_(active_unknown|whole_string|zero_decimals)$`)},
	"cryptobot": {arrange: arrangeCryptoBot,
		down: regexp.MustCompile(broken + `|check_unauthorized_by_name$|status_(amount_number|another_invoice|in_crypto)$`)},
	"platega": {arrange: arrangePlatega,
		down: regexp.MustCompile(broken + `|check_found$|invoice_redirect_link$|status_no_amount$`)},
	"rollypay": {arrange: arrangeRollyPay, loose: []string{"error", "pay_url"},
		down: regexp.MustCompile(broken + `|check_(no_terminals|terminal_without_id)$|invoice_again_(none|another_order|wrapped)$|status_amount_number$`)},
	"tribute": {arrange: arrangeTribute, loose: []string{"message"},
		down: regexp.MustCompile(broken + `|status_learned_(no_price|another_product)$|purchase_learned_without_price`)},
	"yookassa": {arrange: arrangeYooKassa, loose: []string{"created_at", "description", "paid", "refundable"},
		down: regexp.MustCompile(broken + `|check_names_parameter$|invoice_receipt_required$|refund_(canceled|part)$|status_another_payment$`)},
}

// natural are the goldens broken takes in although the fake answers so itself.
var natural = regexp.MustCompile(`^(platega|rollypay|yookassa)/status_http_404$|^tribute/(status_learned_http_404|invoice_no_link)$`)

// askew are fields a golden has of another invoice than the one it asks for.
var askew = map[string][]string{"cryptobot/invoice_usd": {"amount", "fiat"}}

// TestGoldens plays every golden of the v1 adapters: the fake has to take each request as v1 sent it,
// and to answer as the provider did.
func TestGoldens(t *testing.T) {
	for name, g := range goldens {
		dir := filepath.Join("..", "..", "payments", name, "testdata", "v1")
		shop := shopOf(t, filepath.Join(dir, "check.json"))
		err := filepath.WalkDir(dir, func(file string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			id := name + "/" + strings.TrimSuffix(d.Name(), ".json")
			t.Run(id, func(t *testing.T) {
				played, err := providertest.LoadGoldens(file)
				if err != nil {
					t.Fatal(err)
				}
				g.play(t, id, shop, played)
			})
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}

// shopOf is the shop whose key is the right one: a golden with another is of a wrong key.
func shopOf(t *testing.T, file string) account {
	t.Helper()
	played, err := providertest.LoadGoldens(file)
	if err != nil {
		t.Fatal(err)
	}
	shop := account{Credentials: map[string]string{}}
	for name, value := range played[0].Settings {
		if text, is := value.(string); is {
			shop.Credentials[name] = text
		}
	}
	for name, value := range played[0].Secrets {
		shop.Credentials[name] = value
	}
	return shop
}

func (g golden) play(t *testing.T, id string, shop account, played []providertest.Golden) {
	if !slices.ContainsFunc(played, func(one providertest.Golden) bool { return len(one.Provider) > 0 }) {
		t.Skip("nothing goes to the provider")
	}
	g.loose = slices.Concat(g.loose, askew[id])
	s := newStand(t, netip.Addr{})
	down := false
	for _, one := range played {
		for _, e := range one.Provider {
			p := s.providerAt(e.URL)
			s.must(http.MethodPut, "/"+p.name+"/account", shop, nil)
			if strings.HasSuffix(id, "/check_wrong_key") || g.arrange(p, &e) {
				g.compare(t, s, e)
				continue
			}
			down = true
			g.playDown(t, s, p, e)
		}
	}
	if want := g.down.MatchString(id) && !natural.MatchString(id); down != want {
		t.Errorf("played by an outage: %v, want %v", down, want)
	}
}

func (s *stand) providerAt(address string) *provider {
	u, err := url.Parse(address)
	if err != nil || s.fleet.byHost[u.Host] == nil {
		s.t.Fatalf("no fake at %s", address)
	}
	return s.fleet.byHost[u.Host]
}

func (s *stand) send(e providertest.Exchange) (int, []byte, error) {
	headers := map[string]string{"X-Nonce": newUUID()}
	for name, value := range e.Headers {
		headers[name] = value
	}
	return s.ask(e.Method, e.URL, headers, e.Body)
}

func (g golden) compare(t *testing.T, s *stand, e providertest.Exchange) {
	t.Helper()
	status, body, err := s.send(e)
	if err != nil || status != e.Answer.Status {
		t.Fatalf("%s %s: %d %s %v, want %d", e.Method, e.URL, status, body, err, e.Answer.Status)
	}
	if e.Answer.Body == "" {
		return
	}
	want, got := readJSON(t, []byte(e.Answer.Body)), readJSON(t, body)
	if where := g.differ("", want, got); where != "" {
		t.Fatalf("%s %s answers\n%s\nwant\n%s\ndiffers at %s", e.Method, e.URL, body, e.Answer.Body, where)
	}
}

// playDown has the outage answer, then sends the request to the fake at work: it has to know it.
func (g golden) playDown(t *testing.T, s *stand, p *provider, e providertest.Exchange) {
	t.Helper()
	if e.Answer.Status == 0 {
		s.must(http.MethodPut, "/"+p.name+"/outage", outage{Mode: outageSilent}, nil)
		s.client.Timeout = 100 * time.Millisecond
		if status, body, err := s.send(e); err == nil {
			t.Fatalf("a silent provider answered %d %s", status, body)
		}
		s.client.Timeout = 10 * time.Second
	} else {
		s.must(http.MethodPut, "/"+p.name+"/outage", outage{Mode: outageAnswer, Status: e.Answer.Status, Body: e.Answer.Body}, nil)
		if status, body, err := s.send(e); err != nil || status != e.Answer.Status || string(body) != e.Answer.Body {
			t.Fatalf("%d %s %v, want %d %s", status, body, err, e.Answer.Status, e.Answer.Body)
		}
	}
	s.must(http.MethodPut, "/"+p.name+"/outage", outage{Mode: outageOff}, nil)
	status, body, err := s.send(e)
	if err != nil || status == http.StatusUnauthorized || strings.Contains(s.log.String(), "unknown path") {
		t.Fatalf("the fake does not know %s %s: %d %s %v", e.Method, e.URL, status, body, err)
	}
	if e.Method == http.MethodPost && !strings.HasSuffix(e.URL, "/refunds") && status != http.StatusOK && status != http.StatusConflict {
		t.Fatalf("the fake refuses %s: %d %s", e.Body, status, body)
	}
}

func readJSON(t *testing.T, raw []byte) any {
	t.Helper()
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		t.Fatalf("%s: %v", raw, err)
	}
	return v
}

// differ names the first place where got lacks what want has. What want does not name, a golden
// has nothing to say about.
func (g golden) differ(at string, want, got any) string {
	switch w := want.(type) {
	case map[string]any:
		have, _ := got.(map[string]any)
		for name, value := range w {
			if slices.Contains(g.loose, name) && have[name] != nil || name == "id" && w["type"] == "error" {
				continue
			}
			if where := g.differ(path.Join(at, name), value, have[name]); where != "" {
				return where
			}
		}
		return ""
	case []any:
		have, _ := got.([]any)
		if len(have) != len(w) {
			return at + ": another length"
		}
		for i := range w {
			if where := g.differ(at+"[]", w[i], have[i]); where != "" {
				return where
			}
		}
		return ""
	case json.Number:
		have, _ := got.(json.Number)
		a, aOK := new(big.Rat).SetString(w.String())
		b, bOK := new(big.Rat).SetString(have.String())
		if aOK && bOK && a.Cmp(b) == 0 {
			return ""
		}
	case nil:
		if have, isList := got.([]any); got == nil || isList && len(have) == 0 {
			return ""
		}
	default:
		if want == got {
			return ""
		}
	}
	return at
}

// put is a bill the provider has had before the golden began.
func put(p *provider, b bill) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	b.Changed = time.Now()
	if had := p.bills.byID[b.ID]; had != nil {
		*had = b
	} else {
		p.bills.add(b)
	}
	return true
}

// give is the id of what the provider creates next.
func give(p *provider, id string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.newID = func() string { return id }
	return id != ""
}

// read reads the answer of a golden; false is one the fake cannot give.
func read(e *providertest.Exchange, status int, into any) bool {
	return e.Answer.Status == status && json.Unmarshal([]byte(e.Answer.Body), into) == nil
}

func arrangeCardlink(p *provider, e *providertest.Exchange) bool {
	var a struct {
		Success  any         `json:"success"`
		Message  string      `json:"message"`
		Bill     string      `json:"bill_id"`
		Link     string      `json:"link_url"`
		Page     string      `json:"link_page_url"`
		ID       string      `json:"id"`
		Order    string      `json:"order_id"`
		Status   string      `json:"status"`
		Active   *bool       `json:"active"`
		Amount   json.Number `json:"amount"`
		Currency string      `json:"currency_in"`
	}
	switch {
	case read(e, http.StatusForbidden, &a):
		return a.Message == "api:error.bill_not_found" || a.Message == "api:error.shop_not_found"
	case read(e, http.StatusUnprocessableEntity, &a):
		p.mu.Lock()
		p.shop.Credentials["shop_domain"] = "another.example.com"
		p.mu.Unlock()
		return strings.Contains(e.Body, "success_url") && strings.Contains(e.Answer.Body, "errors")
	case !read(e, http.StatusOK, &a):
		return false
	case a.Bill != "":
		return a.Link != "" && strings.HasPrefix(a.Page, "https://") && give(p, a.Bill)
	case a.ID != "":
		return a.Active != nil && a.Currency != "" && !strings.Contains(e.Answer.Body, `"amount":"`) &&
			put(p, bill{ID: a.ID, Order: a.Order, Status: a.Status, Closed: !*a.Active, Amount: a.Amount.String(), Currency: a.Currency})
	}
	return a.Success == "true"
}

func arrangeCryptoBot(p *provider, e *providertest.Exchange) bool {
	type invoice struct {
		ID      json.Number `json:"invoice_id"`
		Status  string      `json:"status"`
		Fiat    string      `json:"fiat"`
		Amount  any         `json:"amount"`
		Payload string      `json:"payload"`
		Link    string      `json:"bot_invoice_url"`
		App     int         `json:"app_id"`
		Items   []invoice   `json:"items"`
	}
	var a struct {
		OK     bool    `json:"ok"`
		Result invoice `json:"result"`
	}
	if !read(e, http.StatusOK, &a) || !a.OK {
		return false
	}
	if strings.HasSuffix(e.URL, "/getInvoices") {
		for _, i := range slices.Backward(a.Result.Items) {
			amount, text := i.Amount.(string)
			if !text || i.Fiat == "" || strings.Contains(e.Body, "999") {
				return false
			}
			put(p, bill{ID: i.ID.String(), Order: i.Payload, Status: i.Status, Amount: amount, Currency: i.Fiat})
		}
		return true
	}
	return a.Result.App != 0 || a.Result.Link != "" && give(p, a.Result.ID.String())
}

func arrangePlatega(p *provider, e *providertest.Exchange) bool {
	var a struct {
		ID      string `json:"id"`
		Made    string `json:"transactionId"`
		Status  string `json:"status"`
		URL     string `json:"url"`
		Order   string `json:"payload"`
		Details struct {
			Amount   json.Number `json:"amount"`
			Currency string      `json:"currency"`
		} `json:"paymentDetails"`
	}
	switch {
	case e.Method == http.MethodGet && e.Answer.Status == http.StatusNotFound:
		return true
	case !read(e, http.StatusOK, &a):
		return false
	case a.ID != "":
		return a.Details.Currency != "" &&
			put(p, bill{ID: a.ID, Order: a.Order, Status: a.Status, Amount: a.Details.Amount.String(), Currency: a.Details.Currency})
	}
	return a.Status != "" && give(p, a.Made)
}

func arrangeRollyPay(p *provider, e *providertest.Exchange) bool {
	const order = "mikan-4217"
	type payment struct {
		ID       string `json:"payment_id"`
		Order    string `json:"order_id"`
		Status   string `json:"status"`
		Link     string `json:"pay_url"`
		Amount   any    `json:"amount"`
		Currency string `json:"payment_currency"`
	}
	have := func(one payment) bool {
		amount, text := one.Amount.(string)
		return text && one.Currency != "" && one.Order == order &&
			put(p, bill{ID: one.ID, Order: one.Order, Status: one.Status, Amount: amount, Currency: one.Currency})
	}
	var one payment
	var list []struct {
		payment
		Terminal string `json:"id"`
	}
	single := strings.Contains(e.URL, "/payments/")
	switch {
	case single && e.Answer.Status == http.StatusNotFound:
		return true
	case e.Method == http.MethodPost && e.Answer.Status == http.StatusConflict:
		return put(p, bill{ID: "pay_a1b2c3d4-e5f6-7890-abcd-ef1234567890", Order: order, Status: "created", Amount: "199.00", Currency: "RUB"})
	case read(e, http.StatusOK, &list):
		if len(list) != 1 {
			return false
		}
		if list[0].Terminal != "" {
			return true
		}
		// v1 was told of the payments of an order in a bare list, and RollyPay documents an object.
		e.Answer.Body = `{"items":` + e.Answer.Body + `,"total":1}`
		return have(list[0].payment)
	case !read(e, http.StatusOK, &one):
		return false
	case single:
		return have(one)
	}
	return one.Order != "" && one.Link != "" && give(p, one.ID)
}

func arrangeTribute(p *provider, e *providertest.Exchange) bool {
	var page struct {
		Rows []product `json:"rows"`
		Meta *struct {
			Total int `json:"total"`
		} `json:"meta"`
	}
	set := p.controls["PUT /tribute/products"]
	shelf := func(products []product) bool {
		raw, err := json.Marshal(products)
		if err == nil {
			_, err = set(raw)
		}
		return err == nil
	}
	var one product
	list := !strings.Contains(e.URL, "/products/")
	switch {
	case !list && e.Answer.Status == http.StatusNotFound:
		return shelf(nil)
	case list && read(e, http.StatusOK, &page) && page.Meta != nil:
		// The goldens list a physical product among the digital ones asked for; the fake does not.
		had := len(page.Rows)
		page.Rows = slices.DeleteFunc(page.Rows, func(one product) bool { return one.Type != "digital" })
		page.Meta.Total -= had - len(page.Rows)
		body, err := json.Marshal(page)
		if err != nil {
			return false
		}
		e.Answer.Body = string(body)
		// The shelf of two pages has a product for every row that is on the other one.
		products := make([]product, 0, page.Meta.Total)
		for range page.Meta.Total - len(page.Rows) {
			products = append(products, product{ID: 1, Type: "digital"})
		}
		if strings.Contains(e.URL, "page=1&") {
			return shelf(append(page.Rows, products...))
		}
		return shelf(append(products, page.Rows...))
	case !list && read(e, http.StatusOK, &one):
		return one.Amount != 0 && strings.HasSuffix(e.URL, "/"+strconv.FormatInt(one.ID, 10)) && shelf([]product{one})
	}
	return false
}

func arrangeYooKassa(p *provider, e *providertest.Exchange) bool {
	var a struct {
		Account string         `json:"account_id"`
		ID      string         `json:"id"`
		Status  string         `json:"status"`
		Amount  yooKassaAmount `json:"amount"`
	}
	switch {
	case e.Method == http.MethodGet && strings.Contains(e.URL, "/payments/") && e.Answer.Status == http.StatusNotFound:
		return true
	case !read(e, http.StatusOK, &a):
		return false
	case strings.HasSuffix(e.URL, "/refunds"):
		return a.Status == "succeeded" && give(p, a.ID)
	case e.Method == http.MethodPost:
		return a.Amount.Value != "" && give(p, a.ID)
	case strings.HasSuffix(e.URL, "/payments/"+a.ID) && a.ID != "":
		return a.Amount.Currency != "" && put(p, bill{ID: a.ID, Status: a.Status, Amount: a.Amount.Value, Currency: a.Amount.Currency})
	}
	return a.Account != ""
}
