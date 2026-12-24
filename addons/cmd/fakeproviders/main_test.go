package main

import (
	"context"
	"crypto/x509"
	"encoding/pem"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	yooShop, yooKey = "123456", "test_key-for-the-stand"
	yooOrder        = `{"amount":{"value":"199.00","currency":"RUB"},"capture":true,"description":"VPN","confirmation":{"type":"redirect","return_url":"https://panel.example.com/tg"},"metadata":{"mikan_payment_id":"4217"}}`
	yooPayments     = "https://api.yookassa.ru/v3/payments"
	rollyKey        = "rpk_key-for-the-stand"
)

// panel takes notifications as mikan does, and asks the provider about the bill meanwhile.
type panel struct {
	*httptest.Server
	got    chan taken
	during func()
}

// taken is a notification as the panel got it.
type taken struct {
	header     http.Header
	body, from string
}

func newPanel(t *testing.T) *panel {
	t.Helper()
	p := &panel{got: make(chan taken, 8), during: func() {}}
	p.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		p.during()
		from, _, _ := net.SplitHostPort(r.RemoteAddr)
		p.got <- taken{header: r.Header, body: string(body), from: from}
		w.WriteHeader(http.StatusAccepted)
	}))
	t.Cleanup(p.Close)
	return p
}

func (s *stand) openYooKassa(notifyURL string) string {
	s.t.Helper()
	s.must(http.MethodPut, "/yookassa/account",
		account{Credentials: map[string]string{"shop_id": yooShop, "secret_key": yooKey}, NotifyURL: notifyURL}, nil)
	status, body, err := s.askYooKassa(http.MethodPost, yooPayments, "mikan-4217", yooOrder)
	if err != nil || status != http.StatusOK {
		s.t.Fatalf("a payment: %d %s %v", status, body, err)
	}
	var bills []bill
	s.must(http.MethodGet, "/yookassa/bills", nil, &bills)
	return bills[len(bills)-1].ID
}

func (s *stand) askYooKassa(method, url, key, body string) (int, []byte, error) {
	r := http.Request{Header: http.Header{}}
	r.SetBasicAuth(yooShop, yooKey)
	return s.ask(method, url, map[string]string{"Authorization": r.Header.Get("Authorization"), "Idempotence-Key": key, "Content-Type": typeJSON}, body)
}

// TestPaidAndTold is the way of a payment on a stand: paid with another sum, told of to a panel that
// asks for it before it answers, told of again, forged, refunded.
func TestPaidAndTold(t *testing.T) {
	s, mikan := newStand(t, netip.MustParseAddr("127.0.0.2")), newPanel(t)
	id := s.openYooKassa(mikan.URL + "/pay/addon/yookassa/token-of-the-panel")
	at := "/yookassa/bills/" + id
	if status, _ := s.call(http.MethodPost, at+"/notify", nil); status != http.StatusConflict {
		t.Fatalf("an open payment is told of: %d", status)
	}
	var paid bill
	s.must(http.MethodPost, at+"/pay", payment{Amount: "1.00", Currency: "USD"}, &paid)
	if paid.Status != "succeeded" || paid.Amount != "1.00" || paid.Currency != "USD" || !paid.Closed {
		t.Fatalf("paid: %+v", paid)
	}
	mikan.during = func() {
		if status, body, err := s.askYooKassa(http.MethodGet, yooPayments+"/"+id, "", ""); err != nil || !strings.Contains(string(body), `"succeeded"`) {
			t.Errorf("asked from the notification: %d %s %v", status, body, err)
		}
	}
	told := make([]taken, 3)
	for i := range told {
		var answered struct{ Status int }
		s.must(http.MethodPost, at+"/notify", object{"forged": i == 2}, &answered)
		if told[i] = <-mikan.got; answered.Status != http.StatusAccepted {
			t.Fatalf("the status of the panel: %d", answered.Status)
		}
	}
	if told[0].body != told[1].body || told[0].from != "127.0.0.2" || told[1].from != "127.0.0.2" || told[2].from == "127.0.0.2" {
		t.Fatalf("told: %+v", told)
	}
	for _, how := range []string{"pay", "cancel"} {
		if status, _ := s.call(http.MethodPost, at+"/"+how, nil); status != http.StatusConflict {
			t.Errorf("%s of a paid bill: %d", how, status)
		}
	}
	s.must(http.MethodPost, at+"/refund", nil, nil)
	if status, _ := s.call(http.MethodPost, at+"/refund", nil); status != http.StatusConflict {
		t.Errorf("refunded twice: %d", status)
	}
	if log := s.log.String(); strings.Contains(log, yooKey) || strings.Contains(log, "token-of-the-panel") {
		t.Errorf("a secret is in the log: %s", log)
	}
}

// TestForgedSignature: a forged notification has the bill of the true one and not its signature.
func TestForgedSignature(t *testing.T) {
	s, mikan := newStand(t, netip.Addr{}), newPanel(t)
	for _, c := range []struct{ provider, signature string }{{"cardlink", ""}, {"cryptobot", "Crypto-Pay-Api-Signature"}, {"platega", "X-Secret"},
		{"rollypay", "X-Signature"}, {"tribute", "Trbt-Signature"}} {
		p := s.fleet.named(c.provider)
		shop := account{Credentials: map[string]string{}, NotifyURL: mikan.URL}
		for _, name := range p.needs {
			shop.Credentials[name] = name + "-of-the-stand"
		}
		s.must(http.MethodPut, "/"+p.name+"/account", shop, nil)
		put(p, bill{ID: "17", Order: "mikan-4217", Status: p.words.paid, Amount: "199.00", Currency: "RUB"})
		s.must(http.MethodPost, "/"+p.name+"/bills/17/notify", nil, nil)
		s.must(http.MethodPost, "/"+p.name+"/bills/17/notify", object{"forged": true}, nil)
		genuine, forged := <-mikan.got, <-mikan.got
		if c.signature == "" {
			if genuine.body == forged.body {
				t.Errorf("%s: the forged one is the true one", p.name)
			}
			continue
		}
		if genuine.body != forged.body || genuine.header.Get(c.signature) == "" || genuine.header.Get(c.signature) == forged.header.Get(c.signature) {
			t.Errorf("%s: %+v and forged %+v", p.name, genuine, forged)
		}
	}
	// Without an address of its own nothing tells a forged one of YooKassa.
	id := s.openYooKassa(mikan.URL)
	s.must(http.MethodPost, "/yookassa/bills/"+id+"/cancel", nil, nil)
	if status, body := s.call(http.MethodPost, "/yookassa/bills/"+id+"/notify", object{"forged": true}); status != http.StatusConflict {
		t.Errorf("a forged one of YooKassa: %d %s", status, body)
	}
}

func TestNoticeNotTaken(t *testing.T) {
	s, mikan := newStand(t, netip.Addr{}), newPanel(t)
	id := s.openYooKassa(mikan.URL + "/pay/addon/yookassa/token-of-the-panel")
	s.must(http.MethodPost, "/yookassa/bills/"+id+"/pay", nil, nil)
	mikan.Close()
	status, body := s.call(http.MethodPost, "/yookassa/bills/"+id+"/notify", nil)
	if status != http.StatusBadGateway || strings.Contains(string(body), "token-of-the-panel") {
		t.Errorf("%d %s", status, body)
	}
}

// TestRefundedOnce: a key gives one refund however often it is sent, and no more goes back than came.
func TestRefundedOnce(t *testing.T) {
	s := newStand(t, netip.Addr{})
	id := s.openYooKassa("")
	refund := func(key, value string) int {
		status, _, err := s.askYooKassa(http.MethodPost, "https://api.yookassa.ru/v3/refunds", key, `{"amount":{"value":"`+value+`","currency":"RUB"},"payment_id":"`+id+`"}`)
		if err != nil {
			t.Fatal(err)
		}
		return status
	}
	if status := refund("early", "1.00"); status != http.StatusBadRequest {
		t.Errorf("a refund of an unpaid payment: %d", status)
	}
	s.must(http.MethodPost, "/yookassa/bills/"+id+"/pay", nil, nil)
	for _, c := range []struct {
		key, value string
		want       int
	}{{"first", "150.00", http.StatusOK}, {"first", "150.00", http.StatusOK}, {"first", "1.00", http.StatusBadRequest}, {"second", "50.00", http.StatusBadRequest}, {"", "1.00", http.StatusBadRequest}} {
		if status := refund(c.key, c.value); status != c.want {
			t.Errorf("%q of %s: %d, want %d", c.key, c.value, status, c.want)
		}
	}
	var b bill
	if s.must(http.MethodGet, "/yookassa/bills/"+id, nil, &b); b.Refunded != "150.00" {
		t.Errorf("refunded: %s", b.Refunded)
	}
	// The same key gives the same payment too.
	if s.openYooKassa("") != id {
		t.Error("two payments for one Idempotence-Key")
	}
}

func TestUnknownPath(t *testing.T) {
	s := newStand(t, netip.Addr{})
	for _, p := range s.fleet.providers {
		for _, asked := range []string{"/unknown-" + p.name, "/api//" + p.name} {
			if status, _, err := s.ask(http.MethodGet, "https://"+p.host+asked, nil, ""); err != nil || status != http.StatusNotFound {
				t.Errorf("%s%s: %d %v", p.host, asked, status, err)
			}
			if !strings.Contains(s.log.String(), `msg="unknown path" provider=`+p.name+" method=GET path="+asked+"\n") {
				t.Errorf("%s%s is not in the log", p.host, asked)
			}
		}
	}
}

// TestOtherNames: the process is the providers and nobody else.
func TestOtherNames(t *testing.T) {
	s := newStand(t, netip.Addr{})
	if status, _, err := s.ask(http.MethodGet, "https://api.telegram.org/", nil, ""); err == nil {
		t.Errorf("a stranger's name: %d", status)
	}
	r, err := http.NewRequest(http.MethodGet, yooPayments+"/1", nil)
	if err != nil {
		t.Fatal(err)
	}
	r.Host = "cardlink.link"
	resp, err := s.client.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusMisdirectedRequest {
		t.Errorf("another Host than the name of the handshake: %d", resp.StatusCode)
	}
}

// TestKeys: no account, another key and a used nonce are refused alike.
func TestKeys(t *testing.T) {
	s := newStand(t, netip.Addr{})
	terminals := func(key, nonce string) int {
		status, _, err := s.ask(http.MethodGet, "https://rollypay.io/api/v1/terminals", map[string]string{"X-API-Key": key, "X-Nonce": nonce}, "")
		if err != nil {
			t.Fatal(err)
		}
		return status
	}
	if status := terminals("", "0"); status != http.StatusUnauthorized {
		t.Errorf("no account: %d", status)
	}
	s.must(http.MethodPut, "/rollypay/account", account{Credentials: map[string]string{"api_key": rollyKey, "signing_secret": "whsec"}}, nil)
	for _, c := range []struct {
		key, nonce string
		want       int
	}{{rollyKey, "1", http.StatusOK}, {rollyKey, "1", http.StatusUnauthorized}, {rollyKey, "", http.StatusUnauthorized}, {"another", "2", http.StatusUnauthorized}} {
		if status := terminals(c.key, c.nonce); status != c.want {
			t.Errorf("%s %q: %d, want %d", c.key, c.nonce, status, c.want)
		}
	}
}

func TestControlRefusals(t *testing.T) {
	s := newStand(t, netip.Addr{})
	open := s.openYooKassa("")
	for _, c := range []struct {
		method, path string
		body         any
		want         int
	}{
		{http.MethodPut, "/paypal/account", object{}, http.StatusNotFound},
		{http.MethodPut, "/yookassa/account", object{"credentials": object{"shop_id": "1"}}, http.StatusBadRequest},
		{http.MethodPut, "/cryptobot/account", object{"credentials": object{"token": "1:a"}, "notify_url": "panel.example.com"}, http.StatusBadRequest},
		{http.MethodPut, "/yookassa/account", object{"key": "1"}, http.StatusBadRequest},
		{http.MethodPut, "/yookassa/outage", object{"mode": "answer"}, http.StatusBadRequest},
		{http.MethodPut, "/yookassa/outage", object{"mode": "slow"}, http.StatusBadRequest},
		{http.MethodGet, "/yookassa/bills/none", nil, http.StatusNotFound},
		{http.MethodPost, "/yookassa/bills/none/pay", nil, http.StatusNotFound},
		{http.MethodPost, "/yookassa/bills/none/notify", nil, http.StatusNotFound},
		{http.MethodPost, "/yookassa/bills/" + open + "/burn", nil, http.StatusNotFound},
		{http.MethodPost, "/yookassa/bills/" + open + "/pay", object{"amount": "-1"}, http.StatusBadRequest},
		{http.MethodPost, "/yookassa/bills/" + open + "/refund", nil, http.StatusConflict},
		{http.MethodPost, "/tribute/purchases", object{"product_id": 11, "telegram_user_id": 5}, http.StatusBadRequest},
		{http.MethodPut, "/tribute/products", strings.Repeat("a", controlMax), http.StatusRequestEntityTooLarge},
	} {
		if status, body := s.call(c.method, c.path, c.body); status != c.want {
			t.Errorf("%s %s %v: %d %.200s, want %d", c.method, c.path, c.body, status, body, c.want)
		}
	}
}

// TestPurchase: Tribute has no bill until a product is bought, and tells of it at once.
func TestPurchase(t *testing.T) {
	s, mikan := newStand(t, netip.Addr{}), newPanel(t)
	s.must(http.MethodPut, "/tribute/account", account{Credentials: map[string]string{"api_key": "trb"}, NotifyURL: mikan.URL}, nil)
	s.must(http.MethodPut, "/tribute/products", []product{{ID: 11, Type: "digital", Amount: 5, Currency: "RUB", Status: "approved"}}, nil)
	var bought bill
	s.must(http.MethodPost, "/tribute/purchases", object{"product_id": 11, "telegram_user_id": 7012345678}, &bought)
	if bought.Amount != "0.05" {
		t.Errorf("amount %s", bought.Amount)
	}
	s.must(http.MethodPost, "/tribute/bills/"+bought.ID+"/notify", nil, nil)
	if got := <-mikan.got; !strings.Contains(got.body, `"purchase_id":`+bought.ID) || !strings.Contains(got.body, `"amount":5,`) ||
		!strings.Contains(got.body, `"telegram_user_id":7012345678`) {
		t.Errorf("told: %s", got.body)
	}
	if status, _ := s.call(http.MethodPost, "/tribute/bills/"+bought.ID+"/cancel", nil); status != http.StatusConflict {
		t.Errorf("a purchase is canceled: %d", status)
	}
}

func TestRun(t *testing.T) {
	log := slog.New(slog.DiscardHandler)
	var out strings.Builder
	if err := run(context.Background(), []string{"-hosts"}, &out, log); err != nil {
		t.Fatal(err)
	}
	const hosts = "cardlink.link\npay.crypt.bot\ntestnet-pay.crypt.bot\napp.platega.io\nrollypay.io\ntribute.tg\napi.yookassa.ru\n"
	if out.String() != hosts {
		t.Errorf("-hosts: %s", out.String())
	}
	if err := run(context.Background(), nil, &out, log); err == nil {
		t.Error("no certificate is no error")
	}
	stopped, stop := context.WithCancel(context.Background())
	stop()
	addresses := []string{"-listen", "127.0.0.1:0", "-control", "127.0.0.1:0"}
	whole := certificateFiles(t, strings.Fields(hosts)...)
	if err := run(stopped, append(addresses, whole...), &out, log); err != nil {
		t.Errorf("a whole certificate: %v", err)
	}
	if err := run(stopped, append(addresses, certificateFiles(t, "cardlink.link")...), &out, log); err == nil || !strings.Contains(err.Error(), "pay.crypt.bot") {
		t.Errorf("a certificate for one name: %v", err)
	}
}

func certificateFiles(t *testing.T, names ...string) []string {
	t.Helper()
	cert, _ := standCertificate(t, names...)
	key, err := x509.MarshalPKCS8PrivateKey(cert.PrivateKey)
	if err != nil {
		t.Fatal(err)
	}
	certFile, keyFile := filepath.Join(t.TempDir(), "cert.pem"), filepath.Join(t.TempDir(), "key.pem")
	for file, block := range map[string]*pem.Block{certFile: {Type: "CERTIFICATE", Bytes: cert.Certificate[0]}, keyFile: {Type: "PRIVATE KEY", Bytes: key}} {
		if err := os.WriteFile(file, pem.EncodeToMemory(block), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return []string{"-cert", certFile, "-key", keyFile}
}

// TestNotInTheCatalogs: a catalog lists what has a manifest, and this has none.
func TestNotInTheCatalogs(t *testing.T) {
	err := filepath.WalkDir(".", func(file string, d fs.DirEntry, err error) error {
		if err == nil && (d.Name() == "mikan.addon.json" || d.Name() == "adapter.json") {
			t.Errorf("%s puts the fakes into a catalog", file)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}
