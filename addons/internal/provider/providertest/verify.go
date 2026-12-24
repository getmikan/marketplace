package providertest

import (
	"crypto/hmac"
	"crypto/md5"  //nolint:gosec // a provider signs its notifications with MD5
	"crypto/sha1" //nolint:gosec // one of the algorithms of the panel
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"hash"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"
)

const (
	// After failuresMax signatures by one secret that did not fit within failuresWindow the panel checks
	// none, but for those of a notification in hand.
	failuresMax    = 10
	failuresWindow = time.Hour

	algEqual = "equal"

	encodingHex    = "hex"
	encodingBase64 = "base64"
)

// macs are the signatures of data by the value of a secret, for every addon.
var macs = map[string]func(value string, data []byte) []byte{
	"hmac-sha256": func(value string, data []byte) []byte { return hmacOf(sha256.New, []byte(value), data) },
	"hmac-sha1":   func(value string, data []byte) []byte { return hmacOf(sha1.New, []byte(value), data) },
	"hmac-sha512": func(value string, data []byte) []byte { return hmacOf(sha512.New, []byte(value), data) },
}

// paymentMACs are those of the providers, for a notification in hand alone.
var paymentMACs = map[string]func(value string, data []byte) []byte{
	"hmac-sha256-sha256key": func(value string, data []byte) []byte {
		key := sha256.Sum256([]byte(value))
		return hmacOf(sha256.New, key[:], data)
	},
	"md5-colon-secret": func(value string, data []byte) []byte {
		sum := md5.Sum(slices.Concat(data, []byte(":"+value))) //nolint:gosec // see the import
		return sum[:]
	},
}

func hmacOf(newHash func() hash.Hash, key, data []byte) []byte {
	h := hmac.New(newHash, key)
	h.Write(data)
	return h.Sum(nil)
}

type signature struct {
	Data       *string `json:"data"`
	DataBase64 []byte  `json:"data_base64"`
	MAC        string  `json:"mac"`
	Encoding   string  `json:"mac_encoding"`
	Alg        string  `json:"alg"`
}

// secret serves /api/v1/addon/secrets/{name}. No secret of a payment adapter is with delivery: value,
// so /verify is all there is.
func (p *Panel) secret(r *http.Request, path string, raw []byte) reply {
	name, what, _ := strings.Cut(path, "/")
	if what != "verify" {
		return refuse(addonauth.CodeSecretRefOnly, name).reply()
	}
	var s signature
	if err := json.Unmarshal(raw, &s); err != nil || r.Method != http.MethodPost {
		return misformed("body", "json").reply()
	}
	valid, refused := p.verify(r, name, s)
	if refused != nil {
		return refused.reply()
	}
	return jsonReply(http.StatusOK, map[string]bool{"valid": valid})
}

func (p *Panel) verify(r *http.Request, name string, s signature) (bool, *refusal) {
	data := s.DataBase64
	switch {
	case s.Data != nil && s.DataBase64 != nil:
		return false, misformed("body.data_base64", "conflict")
	case s.Data != nil:
		data = []byte(*s.Data)
	case s.DataBase64 == nil:
		return false, misformed("body.data", "required")
	}
	mac, ofPayments := macs[s.Alg], paymentMACs[s.Alg]
	if mac == nil && ofPayments == nil && s.Alg != algEqual {
		return false, misformed("body.alg", "enum")
	}
	if s.Alg == algEqual && s.MAC != "" {
		return false, misformed("body.mac", "conflict")
	}
	if !slices.Contains([]string{"", encodingHex, encodingBase64}, s.Encoding) {
		return false, misformed("body.mac_encoding", "enum")
	}
	// A check of a notification is bounded by the notification: ten forged ones would hold up the real
	// ones for an hour else.
	item := strings.TrimSpace(r.Header.Get("Mikan-Item"))
	ofItem := s.Alg != algEqual && p.queue.useForCheck(item, p.contract.point.Verify.PerItemMax)
	if ofPayments != nil {
		if !ofItem {
			return false, misformed("body.alg", "enum")
		}
		mac = ofPayments
	}
	values := p.valuesFor(r)
	if refused := p.usable(name, values); refused != nil {
		return false, refused
	}
	if s.Alg == algEqual && len(p.manifest.Secrets[name].Hosts) > 0 {
		return false, refuse(addonauth.CodeSecretRefOnly, name)
	}
	valid := s.Alg == algEqual && string(data) == values.secrets[name]
	if mac != nil {
		valid = hmac.Equal(s.given(), mac(values.secrets[name], data))
	}
	if ofItem {
		return valid, nil
	}
	return p.countCheck(name, valid)
}

// given is the signature to check, nil for one that is not written as it says.
func (s signature) given() []byte {
	var mac []byte
	var err error
	if s.Encoding == encodingBase64 {
		mac, err = base64.RawStdEncoding.DecodeString(strings.NewReplacer("-", "+", "_", "/").Replace(strings.TrimRight(s.MAC, "=")))
	} else {
		mac, err = hex.DecodeString(s.MAC)
	}
	if err != nil {
		return nil
	}
	return mac
}

func (p *Panel) countCheck(name string, valid bool) (bool, *refusal) {
	now := p.now()
	p.mu.Lock()
	defer p.mu.Unlock()
	had := slices.DeleteFunc(p.failures[name], func(at time.Time) bool { return now.Sub(at) >= failuresWindow })
	if len(had) >= failuresMax {
		out := refuse(addonauth.CodeRateLimited, "verify_failures")
		out.retryAfter = int((failuresWindow - now.Sub(had[0])).Seconds()) + 1
		return false, out
	}
	if !valid {
		had = append(had, now)
	}
	p.failures[name] = had
	return valid, nil
}
