package provider_test

import (
	"context"
	"encoding/base64"
	"net/http"
	"strings"
	"testing"

	"github.com/getmikan/marketplace/addons/internal/provider"
)

// A forged notification is refused for good; one that could not be checked comes again.
func TestVerify(t *testing.T) {
	sum := strings.Repeat("Ab", 32)
	alg, mac := provider.HMACSHA256KeySHA256, sum
	p, _ := start(t, &shop{webhook: func(ctx context.Context, c *provider.Call, n provider.Notification) (string, error) {
		switch valid, err := c.Verify(ctx, "key", alg, mac, n.Body); {
		case err != nil:
			return "", err
		case !valid:
			return "", provider.BadRequest("the signature does not match the key")
		}
		return "ext-1", nil
	}})
	valid := func(is string) func(http.ResponseWriter, *http.Request) {
		return func(w http.ResponseWriter, _ *http.Request) { reply(w, http.StatusOK, `{"valid": `+is+`}`) }
	}
	for name, c := range map[string]struct {
		alg   provider.Alg
		mac   string
		ask   func(http.ResponseWriter, *http.Request)
		want  string
		asked int
	}{
		"genuine":          {provider.HMACSHA256KeySHA256, sum, valid("true"), `{"external_id":"ext-1"}`, 1},
		"md5":              {provider.MD5ColonSecret, sum[:32], valid("true"), `{"external_id":"ext-1"}`, 1},
		"forged":           {provider.HMACSHA256, sum, valid("false"), "bad_request retry=false", 1},
		"no signature":     {provider.HMACSHA256, "", valid("true"), "bad_request retry=false", 0},
		"a cut one":        {provider.HMACSHA256, sum[:62], valid("true"), "bad_request retry=false", 0},
		"no hex":           {provider.HMACSHA256, strings.Repeat("zz", 32), valid("true"), "bad_request retry=false", 0},
		"enter again":      {provider.HMACSHA256, sum, refused(409, "secret_unset", "key"), "provider_unavailable retry=true", 1},
		"too often":        {provider.HMACSHA256, sum, refused(429, "rate_limited", "verify_failures"), "provider_unavailable retry=true", 1},
		"unknown to panel": {provider.HMACSHA256, sum, refused(422, "validation", "enum"), "adapter_misconfigured retry=false", 1},
		"unknown here":     {"hmac-md4", sum, valid("true"), "adapter_misconfigured retry=false", 0},
	} {
		alg, mac, p.ask = c.alg, c.mac, c.ask
		before := len(p.requests())
		if a := p.do("webhook", webhookItem).String(); a != c.want {
			t.Errorf("%s: %s, want %s", name, a, c.want)
		}
		asked := p.requests()[before:]
		if len(asked) != c.asked {
			t.Errorf("%s: the panel is asked %d times", name, len(asked))
			continue
		}
		if c.asked == 0 {
			continue
		}
		if a := asked[0]; a.item == "" || a.path != "secrets/key/verify" || a.body["alg"] != string(c.alg) || a.body["mac"] != c.mac ||
			a.body["data_base64"] != base64.StdEncoding.EncodeToString([]byte("\xff\x00\xfe{}")) {
			t.Errorf("%s: the panel is asked for %+v", name, a)
		}
	}
}
