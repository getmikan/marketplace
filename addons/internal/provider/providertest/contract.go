package providertest

import (
	"embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"
)

// The contract is read from the JSON copies of mikan's spec/addons, so that this panel and the real
// one go by the same forms, limits and vectors.
//
//go:embed testdata/inbox.json testdata/points.json
var contractFiles embed.FS

const (
	point = "payment.provider"
	// moneyExp is the only exp the panel takes: it counts in hundredths.
	moneyExp = 2
	// payURLMax bounds pay_url, in bytes.
	payURLMax = 2048
)

// The kinds of the lane.
const (
	kindCheck   = "payment.check"
	kindInvoice = "payment.invoice"
	kindStatus  = "payment.status"
	kindWebhook = "payment.webhook"
	kindRefund  = "payment.refund"
)

type contract struct {
	point pointRules
	inbox inboxRules
}

// pointRules is payment.provider of points.yaml.
type pointRules struct {
	Common  fields            `json:"item_common_fields"`
	Invoice fields            `json:"invoice_fields"`
	Bodies  map[string]fields `json:"body_fields"`
	Results map[string]fields `json:"result_fields"`
	Items   []string          `json:"items"`
	Errors  map[string]struct {
		Retry bool `json:"retry"`
	} `json:"errors"`
	Webhook struct {
		Headers struct {
			Dropped         []string `json:"dropped"`
			DroppedPrefixes []string `json:"dropped_prefixes"`
		} `json:"headers"`
	} `json:"webhook"`
	Verify struct {
		PerItemMax int `json:"per_item_max"`
		Vectors    []struct {
			Alg        string `json:"alg"`
			Secret     string `json:"secret"`
			Data       string `json:"data"`
			DataBase64 []byte `json:"data_base64"`
			MAC        string `json:"mac"`
		} `json:"vectors"`
	} `json:"verify"`
}

// inboxRules are the parts of inbox.yaml the lane payments needs.
type inboxRules struct {
	Poll struct {
		PendingMax int `json:"pending_max"`
	} `json:"poll"`
	Problems struct {
		Max        int    `json:"max"`
		MessageMax int    `json:"message_max"`
		Code       string `json:"code"`
	} `json:"problems"`
	Lanes map[string]struct {
		InFlight int `json:"in_flight"`
	} `json:"lanes"`
	Kinds map[string]struct {
		Lane       string `json:"lane"`
		DeadlineMS struct {
			Default int64 `json:"default"`
		} `json:"deadline_ms"`
		Body   json.RawMessage `json:"body"`
		Result json.RawMessage `json:"result"`
	} `json:"kinds"`
}

// fields are the fields of an object as points.yaml describes them.
type fields map[string]field

type field struct {
	Type     string   `json:"type"`
	Required bool     `json:"required"`
	Pattern  string   `json:"pattern"`
	Values   []string `json:"values"`
	Fields   fields   `json:"fields"`
}

func readContract() (*contract, error) {
	c := &contract{}
	var points struct {
		Points map[string]json.RawMessage `json:"points"`
	}
	for name, into := range map[string]any{"inbox": &c.inbox, "points": &points} {
		raw, err := contractFiles.ReadFile("testdata/" + name + ".json")
		if err != nil {
			return nil, err
		}
		if err := json.Unmarshal(raw, into); err != nil {
			return nil, fmt.Errorf("%s.json: %w", name, err)
		}
	}
	if err := json.Unmarshal(points.Points[point], &c.point); err != nil {
		return nil, fmt.Errorf("points.json, %s: %w", point, err)
	}
	return c, nil
}

// checkBody wants body to be one the panel sends with kind.
func (c *contract) checkBody(kind string, body json.RawMessage) error {
	form := maps.Clone(c.point.Common)
	maps.Copy(form, c.point.Bodies[kind])
	if kind == kindInvoice {
		maps.Copy(form, c.point.Invoice)
	}
	return form.check("body", body)
}

// checkResult wants result to be one the panel takes from an adapter with checkout_hosts hosts.
func (c *contract) checkResult(kind string, result json.RawMessage, hosts []string) *Failure {
	if len(result) == 0 {
		result = json.RawMessage("{}")
	}
	err := c.point.Results[kind].check("result", result)
	if err == nil {
		err = c.checkMeaning(kind, result)
	}
	if err != nil {
		return c.panelFailure(codeBadAnswer, err)
	}
	if kind == kindInvoice {
		if err := checkPayURL(result, hosts); err != nil {
			return c.panelFailure(codeCheckoutHost, err)
		}
	}
	return nil
}

// checkMeaning is what the contract says of a result in words alone.
func (c *contract) checkMeaning(kind string, result json.RawMessage) error {
	switch kind {
	case kindStatus:
		var r struct{ Amount money }
		if err := json.Unmarshal(result, &r); err != nil {
			return err
		}
		if r.Amount.Minor < 0 || r.Amount.Exp != moneyExp || r.Amount.Currency == "" {
			return errors.New("the amount is below zero, not in hundredths or without a currency")
		}
	case kindCheck:
		var r struct{ Problems []Problem }
		if err := json.Unmarshal(result, &r); err != nil {
			return err
		}
		return c.checkProblems(r.Problems)
	}
	return nil
}

// Problem is what payment.check says of a field of the form or a secret.
type Problem struct {
	Field   string            `json:"field"`
	Code    string            `json:"code"`
	Message map[string]string `json:"message"`
}

func (c *contract) checkProblems(problems []Problem) error {
	rules := c.inbox.Problems
	if len(problems) > rules.Max {
		return fmt.Errorf("%d problems, the panel takes %d", len(problems), rules.Max)
	}
	code := regexp.MustCompile(rules.Code)
	for _, p := range problems {
		if !code.MatchString(p.Code) {
			return fmt.Errorf("the code %q of a problem is none", p.Code)
		}
		for lang, text := range p.Message {
			if utf8.RuneCountInString(text) > rules.MessageMax {
				return fmt.Errorf("the message of %s in %s is over %d characters", p.Code, lang, rules.MessageMax)
			}
		}
	}
	return nil
}

type money struct {
	Minor    int64  `json:"minor"`
	Currency string `json:"currency"`
	Exp      int    `json:"exp"`
}

// checkPayURL wants pay_url to lead to one of hosts by https and no other way in. The error names the
// host alone: the address is the buyer's.
func checkPayURL(result json.RawMessage, hosts []string) error {
	var r struct {
		PayURL string `json:"pay_url"`
	}
	if err := json.Unmarshal(result, &r); err != nil {
		return err
	}
	u, err := url.Parse(r.PayURL)
	if err != nil || u.Scheme != "https" || u.User != nil || len(r.PayURL) > payURLMax || u.Port() != "" && u.Port() != "443" {
		return errors.New("pay_url is no address of a page of payment")
	}
	host, err := manifest.NormalizeHost(u.Hostname())
	if err != nil || !slices.Contains(hosts, host) {
		return fmt.Errorf("pay_url leads to %s, which is not in checkout_hosts", u.Hostname())
	}
	return nil
}

// check wants raw to be an object of the form f. A field the form does not have is no mistake (§14.2).
func (f fields) check(at string, raw json.RawMessage) error {
	var object map[string]json.RawMessage
	if err := json.Unmarshal(raw, &object); err != nil || object == nil {
		return fmt.Errorf("%s is no object", at)
	}
	for _, name := range slices.Sorted(maps.Keys(f)) {
		value, there := object[name]
		switch {
		case !there && f[name].Required:
			return fmt.Errorf("%s.%s is missing", at, name)
		case there:
			if err := f[name].check(at+"."+name, f[name].Type, value); err != nil {
				return err
			}
		}
	}
	return nil
}

func (f field) check(at, kind string, raw json.RawMessage) error {
	if of, ok := inBrackets(kind, "array"); ok {
		var items []json.RawMessage
		if err := json.Unmarshal(raw, &items); err != nil || items == nil {
			return fmt.Errorf("%s is no list", at)
		}
		for i, item := range items {
			if err := f.check(fmt.Sprintf("%s[%d]", at, i), of, item); err != nil {
				return err
			}
		}
		return nil
	}
	if of, ok := inBrackets(kind, "map"); ok {
		var items map[string]json.RawMessage
		if err := json.Unmarshal(raw, &items); err != nil || items == nil {
			return fmt.Errorf("%s is no object", at)
		}
		for name, item := range items {
			if err := f.check(at+"."+name, of, item); err != nil {
				return err
			}
		}
		return nil
	}
	return f.checkOne(at, kind, raw)
}

func (f field) checkOne(at, kind string, raw json.RawMessage) error {
	if kind == "object" {
		return f.Fields.check(at, raw)
	}
	var value any
	if err := json.Unmarshal(raw, &value); err != nil {
		return fmt.Errorf("%s is no JSON", at)
	}
	fits := false
	switch kind {
	case "string":
		_, fits = value.(string)
	case "boolean":
		_, fits = value.(bool)
	case "int64", "integer":
		number, isNumber := value.(float64)
		fits = isNumber && number == math.Trunc(number)
	}
	if !fits {
		return fmt.Errorf("%s is not of the type %s", at, kind)
	}
	if text, isText := value.(string); isText {
		return f.checkText(at, text)
	}
	return nil
}

func (f field) checkText(at, text string) error {
	if f.Pattern != "" && !regexp.MustCompile(f.Pattern).MatchString(text) {
		return fmt.Errorf("%s does not match %s", at, f.Pattern)
	}
	if len(f.Values) > 0 && !slices.Contains(f.Values, text) {
		return fmt.Errorf("%s is none of %v", at, f.Values)
	}
	if strings.HasSuffix(at, "body_base64") {
		if _, err := base64.StdEncoding.DecodeString(text); err != nil {
			return fmt.Errorf("%s is no base64", at)
		}
	}
	return nil
}

// inBrackets is T of a type such as array<T>.
func inBrackets(kind, outer string) (string, bool) {
	of, ok := strings.CutPrefix(kind, outer+"<")
	return strings.TrimSuffix(of, ">"), ok
}
