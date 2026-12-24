package providertest

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	addon "github.com/Miroshka000/mikan/sdk/addon-go"
)

// golden is a status asked of the provider once.
func golden() Golden {
	return Golden{Name: "status", Op: "status", Settings: map[string]any{"shop_id": "500100"}, Secrets: map[string]string{"secret_key": shopKey},
		Body:   json.RawMessage(`{"external_id": "42"}`),
		Ignore: []string{"X-Nonce"},
		Provider: []Exchange{{Method: http.MethodPost, URL: "https://api.yookassa.ru/v3/payments?id=42", Body: `{"a":1}`,
			Headers: Headers{"Authorization": "Basic NTAwMTAwOmxpdmVfZXhhbXBsZV9rZXlfMDAw", "Content-Type": "application/json"},
			Answer:  ProviderAnswer{Status: http.StatusOK, Body: "paid"}}},
		V1: V1Answer{Status: http.StatusOK, Body: json.RawMessage(`{"status": "paid", "amount": 19900, "currency": "RUB"}`)}}
}

// small is an adapter that asks as golden does.
func small(ctx *addon.Ctx, it *addon.Item) (any, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://api.yookassa.ru/v3/payments?id=42", strings.NewReader(`{"a":1}`))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Nonce", it.ID)
	resp, err := ctx.Secrets.Fetch(req, "secret_key")
	if err != nil {
		return nil, addon.Fail("provider_unavailable", true, err)
	}
	status, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode == http.StatusUnauthorized {
		return nil, addon.Fail("bad_credentials", false, nil)
	}
	return map[string]any{"status": string(status), "amount": money{19900, "RUB", moneyExp}}, nil
}

// TestPlay: a golden passes with an adapter that does what it says, and fails with any other.
func TestPlay(t *testing.T) {
	cases := map[string]struct {
		change func(*Golden)
		says   string // "" for an adapter that keeps to the golden
	}{
		"the same":    {func(*Golden) {}, ""},
		"unreachable": {func(g *Golden) { g.Provider[0].Answer.Status = 0; g.V1 = refused(502, "provider_unavailable") }, ""},
		"refused":     {func(g *Golden) { g.Provider[0].Answer.Status = 401; g.V1 = refused(422, "bad_credentials") }, ""},
		"address":     {func(g *Golden) { g.Provider[0].URL += "0" }, "id=420"},
		"method":      {func(g *Golden) { g.Provider[0].Method = http.MethodPut }, "want PUT"},
		"body":        {func(g *Golden) { g.Provider[0].Body = `{"a": 1}` }, "got the body"},
		"key":         {func(g *Golden) { g.Provider[0].Headers["Authorization"] = "Basic other" }, "got the headers"},
		"header":      {func(g *Golden) { delete(g.Provider[0].Headers, "Content-Type") }, "got the headers"},
		"no nonce":    {func(g *Golden) { g.Ignore = append(g.Ignore, "X-Other") }, "no header X-Other"},
		"one less":    {func(g *Golden) { g.Provider = append(g.Provider, g.Provider[0]) }, "was not asked"},
		"one more":    {func(g *Golden) { g.Provider = nil }, "v1 did not"},
		"result":      {func(g *Golden) { g.V1.Body = json.RawMessage(`{"status": "paid", "amount": 1, "currency": "RUB"}`) }, "v1 answered"},
		"code":        {func(g *Golden) { g.Provider[0].Answer.Status = 401; g.V1 = refused(422, "not_found") }, "want not_found"},
		"retry":       {func(g *Golden) { g.Provider[0].Answer.Status = 401; g.V1 = refused(502, "bad_credentials") }, "retry: true"},
		"no refusal":  {func(g *Golden) { g.V1 = refused(404, "not_found") }, "want the failure not_found"},
	}
	for name, c := range cases {
		g := golden()
		c.change(&g)
		w := &witness{TB: t}
		Play(w, manifestOf(t, "yookassa"), []Golden{g, g}, adapterOf(small))
		said := strings.Join(w.end(), "\n")
		if c.says == "" && said != "" || !strings.Contains(said, c.says) {
			t.Errorf("%s: got %q, want %q in it", name, said, c.says)
		}
	}
}

func refused(status int, code string) V1Answer {
	return V1Answer{Status: status, Body: json.RawMessage(`{"code": "` + code + `", "message": "in words"}`)}
}

// TestRefusedCheck: a check v1 refused with 422 may name the field at fault in v3.
func TestRefusedCheck(t *testing.T) {
	const problem = `{"ok": false, "problems": [{"field": "secret_key", "code": "bad_credentials"}]}`
	for _, c := range []struct {
		v1     V1Answer
		result string
		same   bool
	}{
		{refused(422, "bad_credentials"), problem, true},
		{refused(422, codeBadSettings), problem, true},
		{refused(422, "not_found"), problem, false},
		{refused(502, "bad_credentials"), problem, false},
		{refused(422, "bad_credentials"), `{"ok": true}`, false},
		{V1Answer{Status: 200, Body: json.RawMessage(`{}`)}, problem, false},
	} {
		if err := c.v1.sameOutcome(kindCheck, json.RawMessage(c.result), nil); (err == nil) != c.same {
			t.Errorf("%d %s against %s: %v", c.v1.Status, c.v1.Body, c.result, err)
		}
	}
}

// TestItemOfV1: the body of a request to v1 becomes the item the panel sends now.
func TestItemOfV1(t *testing.T) {
	c, err := readContract()
	if err != nil {
		t.Fatal(err)
	}
	for op, body := range map[string]string{
		"check":   ``,
		"invoice": `{"payment_id": 9007199254740993, "idempotency_key": "mikan-1", "amount": 19900, "currency": "USD", "tg_id": 7012345678}`,
		"status":  `{"external_id": "42"}`,
		"refund":  `{"external_id": "42", "amount": 100}`,
	} {
		g := Golden{Op: op, Body: json.RawMessage(body)}
		item, err := g.item("RUB")
		if err != nil {
			t.Fatal(op, err)
		}
		raw, err := itemBody(item, form{})
		if err != nil {
			t.Fatal(op, err)
		}
		if err := c.checkBody(g.kind(), raw); err != nil {
			t.Errorf("%s: %v", op, err)
		}
		if op == "invoice" && (!strings.Contains(string(raw), "9007199254740993") || !strings.Contains(string(raw), `"currency":"USD"`)) {
			t.Errorf("the invoice is %s", raw)
		}
	}
}

// TestLoadGoldens: a file is one golden or a scenario, headers come in either form, and a field nobody
// reads is a mistake.
func TestLoadGoldens(t *testing.T) {
	const one = `{"name": "a", "op": "check", "provider": [{"method": "GET", "headers": {"A": "1", "B": ["2", "3"]}}]}`
	for content, want := range map[string]int{one: 1, " [" + one + "," + one + "]\n": 2, `{"nam": "a"}`: 0, `[]`: 0} {
		file := filepath.Join(t.TempDir(), "golden.json")
		if err := os.WriteFile(file, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		goldens, err := LoadGoldens(file)
		if len(goldens) != want || (err == nil) != (want > 0) {
			t.Errorf("%s: %d goldens, %v", content, len(goldens), err)
		}
		if want > 0 && (goldens[0].Provider[0].Headers["A"] != "1" || goldens[0].Provider[0].Headers["B"] != "2, 3") {
			t.Errorf("the headers are %v", goldens[0].Provider[0].Headers)
		}
	}
}
