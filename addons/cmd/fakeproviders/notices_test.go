package main

import (
	"encoding/base64"
	"encoding/json"
	"net/netip"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/getmikan/marketplace/addons/internal/provider/providertest"
	"github.com/getmikan/marketplace/addons/spec"
)

// TestSignatureVectors holds the signatures to the vectors of the contract, which the panel's
// /verify is held to as well.
func TestSignatureVectors(t *testing.T) {
	raw, err := spec.Files.ReadFile("points.json")
	if err != nil {
		t.Fatal(err)
	}
	var contract struct {
		Points map[string]struct {
			Verify struct {
				Vectors []struct {
					Alg, Secret, MAC string
					Data             string
					DataBase64       []byte `json:"data_base64"`
				}
			}
		}
	}
	if err := json.Unmarshal(raw, &contract); err != nil {
		t.Fatal(err)
	}
	macs := map[string]func(string, []byte) string{"hmac-sha256-sha256key": cryptoBotMAC, "md5-colon-secret": cardlinkMAC}
	seen := map[string]bool{}
	for _, v := range contract.Points["payment.provider"].Verify.Vectors {
		data := v.DataBase64
		if data == nil {
			data = []byte(v.Data)
		}
		mac := macs[v.Alg]
		if mac == nil {
			t.Fatalf("no provider signs with %s", v.Alg)
		}
		if got := mac(v.Secret, data); got != v.MAC {
			t.Errorf("%s of %q: %s, want %s", v.Alg, data, got, v.MAC)
		}
		seen[v.Alg] = true
	}
	if len(seen) != len(macs) {
		t.Errorf("vectors of %v alone", seen)
	}
}

// TestNoticesOfGoldens has each provider tell of a bill as it did in the goldens v1 took: the
// signature of the golden is ours over its body, and ours goes over a body with all it has.
func TestNoticesOfGoldens(t *testing.T) {
	const order = "mikan-4217"
	yooKassa := bill{ID: "2f1c0000-000f-5000-8000-000000000001", Status: "succeeded", Amount: "199.00", Currency: "RUB"}
	platega := bill{ID: "3fa85f64-5717-4562-b3fc-2c963f66afa6", Order: order, Status: "CONFIRMED", Amount: "199", Currency: "RUB"}
	rolly := bill{ID: "pay_a1b2c3d4-e5f6-7890-abcd-ef1234567890", Order: order, Status: "paid", Amount: "199.00", Currency: "RUB", Changed: time.Unix(1767225600, 0)}
	card := bill{ID: "GkLWvKx3", Order: order, Status: "SUCCESS", Amount: "199.00", Currency: "RUB"}
	purchase := bill{ID: "78901", Status: "paid", Amount: "199.00", Currency: "RUB", Product: 11, Buyer: 7012345678}
	times := []string{"created_at", "sent_at", "purchase_created_at", "request_date", "update_id"}
	for _, c := range []struct {
		golden string
		bill   bill
		change func(b *bill)
		loose  []string
	}{
		{"yookassa/webhook_from_v4", yooKassa, nil, nil},
		{"yookassa/webhook_canceled", yooKassa, func(b *bill) { b.Status = "canceled" }, nil},
		{"yookassa/webhook_refund", yooKassa, func(b *bill) { b.Refunded = b.Amount }, []string{"id"}},
		{"platega/webhook_confirmed", platega, nil, nil},
		{"platega/webhook_canceled", platega, func(b *bill) { b.Status = "CANCELED" }, nil},
		{"rollypay/webhook_paid", rolly, nil, nil},
		{"rollypay/webhook_expired", rolly, func(b *bill) { b.Status = "expired" }, []string{"status"}},
		{"cryptobot/webhook_paid", bill{ID: "7", Order: order, Status: "paid", Amount: "199.00", Currency: "RUB"}, nil, times},
		{"tribute/webhook_no_invoice", purchase, nil, append(times, "product_name", "transaction_id")},
		{"tribute/webhook_refund", purchase, func(b *bill) { b.Refunded = b.Amount }, nil},
		{"cardlink/webhook_success", card, nil, nil},
		{"cardlink/webhook_overpaid", card, func(b *bill) { b.Status = "OVERPAID" }, nil},
		{"cardlink/webhook_underpaid", card, func(b *bill) { b.Status = "UNDERPAID" }, nil},
		{"cardlink/webhook_fail", card, func(b *bill) { b.Status = "FAIL" }, nil},
		{"cardlink/webhook_refund", card, func(b *bill) { b.Refunded = b.Amount }, nil},
	} {
		t.Run(c.golden, func(t *testing.T) {
			name, file, _ := strings.Cut(c.golden, "/")
			dir := filepath.Join("..", "..", "payments", name, "testdata", "v1")
			shop := shopOf(t, filepath.Join(dir, "check.json"))
			header, body := goldenNotice(t, filepath.Join(dir, file+".json"))
			if c.change != nil {
				c.change(&c.bill)
			}
			n, sent := newStand(t, netip.Addr{}).fleet.named(name).notice(shop, c.bill)
			if !sent {
				t.Fatal("nothing is sent")
			}
			g := golden{loose: c.loose}
			if name == "cardlink" {
				sameForm(t, n.body, body, "Id", "PaymentId", "SignatureValue")
			} else if where := g.differ("", readJSON(t, body), readJSON(t, n.body)); where != "" {
				t.Fatalf("%s\nwant %s\ndiffers at %s", n.body, body, where)
			}
			for key, value := range header {
				if isSignature := strings.HasSuffix(key, "-Signature"); isSignature && value != signedAs(name, shop, header, body) {
					t.Errorf("%s of the golden is not ours", key)
				} else if isSignature {
					value = signedAs(name, shop, header, n.body)
					if n.header.Get(key) != value {
						t.Errorf("%s: %s, want %s", key, n.header.Get(key), value)
					}
				} else if n.header.Get(key) != value {
					t.Errorf("%s: %q, want %q", key, n.header.Get(key), value)
				}
			}
		})
	}
}

func goldenNotice(t *testing.T, file string) (providertest.Headers, []byte) {
	t.Helper()
	played, err := providertest.LoadGoldens(file)
	if err != nil {
		t.Fatal(err)
	}
	var sent struct {
		Headers providertest.Headers `json:"headers"`
		Body    string               `json:"body"`
	}
	if err := json.Unmarshal(played[0].Body, &sent); err != nil {
		t.Fatal(err)
	}
	body, err := base64.StdEncoding.DecodeString(sent.Body)
	if err != nil {
		t.Fatal(err)
	}
	return sent.Headers, body
}

func signedAs(name string, shop account, header providertest.Headers, body []byte) string {
	switch name {
	case "cryptobot":
		return cryptoBotMAC(shop.Credentials["token"], body)
	case "rollypay":
		return rollyPayMAC(shop.Credentials["signing_secret"], header["X-Timestamp"], body)
	}
	return hmacSHA256([]byte(shop.Credentials["api_key"]), body)
}

// sameForm compares two postbacks of Cardlink but for ids of its own. A postback whose signed values
// are the golden's has the golden's signature.
func sameForm(t *testing.T, got, want []byte, own ...string) {
	t.Helper()
	a, errGot := url.ParseQuery(string(got))
	b, errWant := url.ParseQuery(string(want))
	if errGot != nil || errWant != nil {
		t.Fatal(errGot, errWant)
	}
	if b.Has("OutSum") && a.Get("SignatureValue") != b.Get("SignatureValue") {
		t.Errorf("SignatureValue %s, want %s", a.Get("SignatureValue"), b.Get("SignatureValue"))
	}
	for _, name := range own {
		if a.Has(name) != b.Has(name) {
			t.Errorf("%s: %v, want %v", name, a.Has(name), b.Has(name))
		}
		a.Del(name)
		b.Del(name)
	}
	if a.Encode() != b.Encode() {
		t.Errorf("%s\nwant %s", a.Encode(), b.Encode())
	}
}

// TestNothingToTell: a provider is silent about an open bill, and Crypto Pay about all but a paid one.
func TestNothingToTell(t *testing.T) {
	for _, p := range newStand(t, netip.Addr{}).fleet.providers {
		statuses := []string{p.words.open}
		if p.signer == "token" {
			statuses = append(statuses, p.words.canceled)
		}
		for _, status := range statuses {
			if n, sent := p.notice(account{}, bill{ID: "1", Status: status}); sent && p.words.open != "" {
				t.Errorf("%s tells of a bill that is %s: %s", p.name, status, n.body)
			}
		}
	}
}
