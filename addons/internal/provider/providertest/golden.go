package providertest

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"strings"
)

// Golden is one call of an adapter as its v1 answered it: what the panel asked, what went to the
// provider and what came back. A file holds one, or a list of them, which is a scenario: they are
// played in their order on one panel, with its KV store kept between them.
//
// The file is written by the test beside the v1 adapter. The keys in it are made up.
type Golden struct {
	Name string `json:"name"`
	// Op is the kind of the item without "payment.": check, invoice, status, webhook or refund.
	Op string `json:"op"`
	// Settings are the fields of the form that are no secrets, Secrets the values of those that are,
	// by the names v1 had them under: v3 keeps both.
	Settings map[string]any    `json:"settings"`
	Secrets  map[string]string `json:"secrets"`
	// Body is the body of the request to v1 without its settings: an amount is in hundredths with
	// the currency beside it, and the body of a notification is base64 in "body". Play makes the item of
	// v3 of it.
	Body json.RawMessage `json:"body"`
	// Provider is every request to the provider, in order, with what it answered.
	Provider []Exchange `json:"provider"`
	// Ignore names the headers of the requests that differ from run to run, such as X-Nonce: they
	// have to be there, with any value.
	Ignore []string `json:"ignore,omitempty"`
	V1     V1Answer `json:"v1"`
}

// Exchange is one request to the provider and its answer.
type Exchange struct {
	Method string `json:"method"`
	// URL is the address at the provider's own host, https and with the query as it was sent.
	URL string `json:"url"`
	// Headers are those the adapter set, and the one with the key. What an HTTP client adds by itself on
	// the way out, such as Content-Length and Accept-Encoding, is not here.
	Headers Headers        `json:"headers,omitempty"`
	Body    string         `json:"body,omitempty"`
	Answer  ProviderAnswer `json:"answer"`
}

// ProviderAnswer is what the provider answered. Status 0 is no answer: the connection broke.
type ProviderAnswer struct {
	Status  int     `json:"status"`
	Headers Headers `json:"headers,omitempty"`
	Body    string  `json:"body,omitempty"`
}

// V1Answer is the answer of the v1 adapter: its HTTP status and JSON body.
type V1Answer struct {
	Status int             `json:"status"`
	Body   json.RawMessage `json:"body"`
}

// Headers are headers by name, each with one value. A list of values reads as joined by commas.
type Headers map[string]string

// UnmarshalJSON takes the form of http.Header too.
func (h *Headers) UnmarshalJSON(raw []byte) error {
	var given map[string]json.RawMessage
	if err := json.Unmarshal(raw, &given); err != nil {
		return err
	}
	*h = make(Headers, len(given))
	for name, value := range given {
		var one string
		var many []string
		if json.Unmarshal(value, &one) != nil {
			if err := json.Unmarshal(value, &many); err != nil {
				return fmt.Errorf("the header %s: %w", name, err)
			}
			one = strings.Join(many, ", ")
		}
		(*h)[name] = one
	}
	return nil
}

// LoadGoldens reads the goldens of a file.
func LoadGoldens(file string) ([]Golden, error) {
	raw, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	if trimmed := bytes.TrimSpace(raw); len(trimmed) == 0 || trimmed[0] != '[' {
		raw = append(append([]byte{'['}, raw...), ']')
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	// A field this package does not know would be a check nobody makes.
	dec.DisallowUnknownFields()
	var goldens []Golden
	if err := dec.Decode(&goldens); err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	if len(goldens) == 0 {
		return nil, fmt.Errorf("%s: no goldens", file)
	}
	return goldens, nil
}
