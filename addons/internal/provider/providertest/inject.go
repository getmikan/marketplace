package providertest

import (
	"bytes"
	"encoding/base64"
	"encoding/hex"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"
	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"
)

// lookedFor is how long a value is before it is looked for, as in the panel: a shorter one would be
// found where it is not meant. The panel takes no shorter one for a secret with hosts.
const lookedFor = 8

// usable wants the manifest to declare the secret name and the admin to have entered it.
func (p *Panel) usable(name string, values form) *refusal {
	_, declared := p.manifest.Secrets[name]
	var out *refusal
	switch {
	case !declared:
		return refuse(addonauth.CodeSecretUnknown, name)
	case values.reenter[name]:
		out = refuse(addonauth.CodeSecretUnset, "reenter")
	case values.secrets[name] == "":
		out = refuse(addonauth.CodeSecretUnset, "unset")
	default:
		return nil
	}
	out.message = name
	return out
}

// inject puts the secrets into a request by inject of the manifest and gives the texts they went out
// as, the longest first. The payment adapters need the places header and basic.
func (p *Panel) inject(out *http.Request, names []string, values form) ([]string, *refusal) {
	var hidden []string
	for _, name := range names {
		secret, value := p.manifest.Secrets[name], values.secrets[name]
		if !slices.ContainsFunc(secret.Hosts, p.isHost(out.URL.Hostname())) {
			return nil, refuse(addonauth.CodeSecretHostDenied, name)
		}
		var header, text string
		switch in := secret.Inject; {
		case in != nil && in.Header != "":
			header, text = in.Header, value
			if in.Format != "" {
				text = strings.Replace(in.Format, "{}", value, 1)
			}
		case in != nil && in.Basic != nil:
			user := in.Basic.User.Const
			if in.Basic.User.Setting != "" {
				user, _ = values.settings[in.Basic.User.Setting].(string)
			}
			if user == "" || strings.Contains(user, ":") {
				return nil, refuse(addonauth.CodeInjectInvalid, "/secrets/"+name)
			}
			pair := base64.StdEncoding.EncodeToString([]byte(user + ":" + value))
			header, text = "Authorization", "Basic "+pair
			hidden = append(hidden, strings.TrimRight(pair, "="))
		default:
			p.t.Errorf("providertest: this panel does not put the secret %s where its manifest says", name)
			return nil, refuse(addonauth.CodeInjectInvalid, "/secrets/"+name)
		}
		if out.Header.Values(header) != nil {
			return nil, refuse(addonauth.CodeInjectInvalid, "/headers/"+header)
		}
		out.Header.Set(header, text)
		hidden = append(hidden, value)
	}
	return hidden, nil
}

// cut puts a mark in place of the texts of hidden and of their usual encodings.
func cut(body []byte, hidden []string) []byte {
	for _, text := range hidden {
		for _, form := range encodings(text) {
			body = bytes.ReplaceAll(body, []byte(form.text), []byte("***"))
		}
	}
	return body
}

// leakIn says in which form b has the value of a secret, "" for none.
func (p *Panel) leakIn(b []byte) string {
	p.mu.Lock()
	known := slices.Clone(p.known)
	p.mu.Unlock()
	for _, value := range known {
		for _, form := range encodings(value) {
			if bytes.Contains(b, []byte(form.text)) {
				return form.name
			}
		}
	}
	return ""
}

type encoding struct{ name, text string }

// encodings are the ways a value may be written in: as it is, in hex, for an address, and in base64
// from each of the three places it may begin at in a longer text.
func encodings(value string) []encoding {
	if utf8.RuneCountInString(value) < lookedFor {
		return nil
	}
	inHex := hex.EncodeToString([]byte(value))
	out := []encoding{{"as it is", value}, {"in hex", inHex}, {"in hex", strings.ToUpper(inHex)}, {"in an address", url.QueryEscape(value)}}
	for before := range 3 {
		whole := base64.RawStdEncoding.EncodeToString(append(make([]byte, before), value...))
		// The characters at both ends share their bits with what stands beside the value.
		from, to := (before*8+5)/6, len(whole)-1
		inner := whole[from:to]
		out = append(out, encoding{"in base64", inner}, encoding{"in base64", strings.NewReplacer("+", "-", "/", "_").Replace(inner)})
	}
	return out
}

// isHost tells whether a host of the manifest is host. The fields of a form open none to a payment
// adapter.
func (p *Panel) isHost(host string) func(manifest.Value) bool {
	return func(of manifest.Value) bool {
		name, err := manifest.NormalizeHost(of.Const)
		return err == nil && name == host
	}
}
