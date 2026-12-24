package providertest

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"
	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"
)

// The limits of net/fetch (egress.yaml, net_fetch).
const (
	fetchesAtOnce     = 8
	fetchSecretsMax   = 4
	fetchAnswerMax    = 1 << 20
	fetchTimeoutMax   = 30 * time.Second
	fetchTimeoutUnset = 10 * time.Second
)

var fetchMethods = []string{http.MethodGet, http.MethodHead, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete}

// The headers of a request that are not the adapter's to set: a denied one is a refusal, a dropped one
// is left out.
var (
	deniedHeaders  = []string{"Host", "Content-Length", "Transfer-Encoding", "Connection", "Upgrade", "Te", "Trailer", "Keep-Alive"}
	deniedPrefix   = "Proxy-"
	droppedHeaders = []string{"Accept-Encoding", "Accept-Charset"}
	rangeHeaders   = []string{"Range", "Request-Range"}
)

// headerName is a token of RFC 9110.
var headerName = regexp.MustCompile("^[!#$%&'*+.^_`|~0-9A-Za-z-]+$")

// The reasons of fetch_failed and egress_denied this panel gives.
const (
	reasonHost     = "host"
	reasonPort     = "port"
	reasonScheme   = "scheme"
	reasonConnect  = "connect"
	reasonTooLarge = "too_large"
	reasonEncoding = "encoding"
)

var (
	errTooLarge = errors.New("the answer is over the limit")
	errEncoding = errors.New("the answer is packed in a way the panel does not know")
)

// Handler is a provider that answers by h. The requests come with the absolute address in their URL,
// so that one handler may stand for several hosts. A handler that waits for the end of the request's
// context is a provider that does not answer.
func Handler(h http.Handler) http.RoundTripper { return handlerTransport{h} }

type handlerTransport struct{ handler http.Handler }

func (t handlerTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	answered := make(chan *http.Response, 1)
	r.RequestURI = r.URL.RequestURI()
	if r.Body == nil {
		r.Body = http.NoBody
	}
	go func() {
		w := httptest.NewRecorder()
		t.handler.ServeHTTP(w, r)
		answered <- w.Result()
	}()
	select {
	case resp := <-answered:
		return resp, nil
	case <-r.Context().Done():
		return nil, r.Context().Err()
	}
}

// fetchRequest is the body of POST /api/v1/addon/net/fetch.
type fetchRequest struct {
	Method     string            `json:"method"`
	URL        string            `json:"url"`
	Headers    map[string]string `json:"headers"`
	Body       string            `json:"body"`
	BodyBase64 []byte            `json:"body_base64"`
	Secrets    []string          `json:"secrets"`
	TimeoutMS  int64             `json:"timeout_ms"`
}

// fetch makes a request for the adapter, as the panel does: to the hosts of api_hosts alone, once, with
// the secrets in their places, and following no redirect.
func (p *Panel) fetch(r *http.Request, raw []byte) reply {
	select {
	case p.fetches <- struct{}{}:
		defer func() { <-p.fetches }()
	default:
		out := refuse(addonauth.CodeRateLimited, "net_fetch")
		out.retryAfter = 1
		return out.reply()
	}
	var asked fetchRequest
	if err := json.Unmarshal(raw, &asked); err != nil {
		return misformed("body", "json").reply()
	}
	out, hidden, refused := p.outgoing(&asked, p.valuesFor(r))
	if refused != nil {
		return refused.reply()
	}
	timeout := fetchTimeoutUnset
	if asked.TimeoutMS != 0 {
		timeout = time.Duration(asked.TimeoutMS) * time.Millisecond
	}
	ctx, cancel := context.WithTimeout(r.Context(), timeout)
	defer cancel()
	answer, refused := p.send(out.WithContext(ctx), hidden)
	if refused != nil {
		return refused.reply()
	}
	return jsonReply(http.StatusOK, answer)
}

// valuesFor is the form a request goes by: that of the draft its item brings, or the saved one.
func (p *Panel) valuesFor(r *http.Request) form {
	if it := p.queue.inHand(strings.TrimSpace(r.Header.Get("Mikan-Item"))); it != nil && it.draft != nil {
		return *it.draft
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.saved.clone()
}

// outgoing is asked as it goes to the provider, with the texts to cut out of the answer.
func (p *Panel) outgoing(asked *fetchRequest, values form) (*http.Request, []string, *refusal) {
	if refused := asked.check(); refused != nil {
		return nil, nil, refused
	}
	header, refused := asked.header()
	if refused != nil {
		return nil, nil, refused
	}
	for _, name := range asked.Secrets {
		if refused := p.usable(name, values); refused != nil {
			return nil, nil, refused
		}
	}
	u, refused := p.address(asked.URL)
	if refused != nil {
		return nil, nil, refused
	}
	body := asked.BodyBase64
	if asked.Body != "" {
		body = []byte(asked.Body)
	}
	out := &http.Request{Method: asked.Method, URL: u, Host: u.Host, Header: header, Proto: "HTTP/1.1", ProtoMajor: 1, ProtoMinor: 1}
	if len(body) > 0 {
		out.Body, out.ContentLength = io.NopCloser(bytes.NewReader(body)), int64(len(body))
	}
	hidden, refused := p.inject(out, asked.Secrets, values)
	return out, hidden, refused
}

// check refuses what is wrong whatever the installation.
func (r *fetchRequest) check() *refusal {
	switch {
	case !slices.Contains(fetchMethods, r.Method):
		return misformed("body.method", "enum")
	case r.TimeoutMS < 0 || r.TimeoutMS > fetchTimeoutMax.Milliseconds():
		return misformed("body.timeout_ms", "range")
	case len(r.Secrets) > fetchSecretsMax:
		return misformed("body.secrets", "too_many")
	case len(slices.Compact(slices.Sorted(slices.Values(r.Secrets)))) < len(r.Secrets):
		return misformed("body.secrets", "duplicate")
	case r.Body != "" && len(r.BodyBase64) > 0:
		return misformed("body.body_base64", "conflict")
	}
	return nil
}

func (r *fetchRequest) header() (http.Header, *refusal) {
	header := http.Header{}
	for _, given := range slices.Sorted(maps.Keys(r.Headers)) {
		name := http.CanonicalHeaderKey(given)
		switch {
		case slices.Contains(droppedHeaders, name):
			continue
		case slices.Contains(deniedHeaders, name) || strings.HasPrefix(name, deniedPrefix),
			len(r.Secrets) > 0 && slices.Contains(rangeHeaders, name):
			return nil, refuse(addonauth.CodeInjectInvalid, "/headers/"+given)
		case !headerName.MatchString(given):
			return nil, misformed("body.headers", "header_name")
		case header[name] != nil:
			return nil, misformed("body.headers", "duplicate")
		case strings.ContainsFunc(r.Headers[given], func(c rune) bool { return c < ' ' && c != '\t' || c == 0x7f }):
			return nil, misformed("body.headers", "header_value")
		}
		header[name] = []string{r.Headers[given]}
	}
	return header, nil
}

// address is where a request goes: https, to a host of the manifest.
func (p *Panel) address(given string) (*url.URL, *refusal) {
	u, err := url.Parse(given)
	switch {
	case err != nil || u.Scheme == "" || u.Hostname() == "" || u.Opaque != "" || u.User != nil || u.Fragment != "":
		return nil, misformed("body.url", "url")
	case u.Scheme != "https":
		return nil, refuse(addonauth.CodeEgressDenied, reasonScheme)
	}
	host, err := manifest.NormalizeHost(u.Hostname())
	if err != nil || !slices.Contains(p.manifest.Contributes.Payment.APIHosts, host) {
		return nil, refuse(addonauth.CodeEgressDenied, reasonHost)
	}
	if u.Port() != "" && u.Port() != "443" {
		return nil, refuse(addonauth.CodeEgressDenied, reasonPort)
	}
	u.Host = host
	return u, nil
}

// fetchAnswer is what the provider answered, without the secrets.
type fetchAnswer struct {
	Status     int         `json:"status"`
	Headers    http.Header `json:"headers"`
	Body       *string     `json:"body,omitempty"`
	BodyBase64 []byte      `json:"body_base64,omitempty"`
}

func (p *Panel) send(out *http.Request, hidden []string) (*fetchAnswer, *refusal) {
	out.Header.Set("Accept-Encoding", "identity")
	if p.provider == nil {
		return nil, refuse(addonauth.CodeFetchFailed, reasonConnect)
	}
	resp, err := p.provider.RoundTrip(out)
	if err != nil {
		return nil, brokenFetch(out.Context(), err)
	}
	defer resp.Body.Close()
	body, err := readAnswer(resp)
	if err != nil {
		return nil, brokenFetch(out.Context(), err)
	}
	answer := &fetchAnswer{Status: resp.StatusCode, Headers: resp.Header.Clone()}
	body = cut(body, hidden)
	for _, values := range answer.Headers {
		for i := range values {
			values[i] = string(cut([]byte(values[i]), hidden))
		}
	}
	if utf8.Valid(body) {
		text := string(body)
		answer.Body = &text
	} else {
		answer.BodyBase64 = body
	}
	return answer, nil
}

func brokenFetch(ctx context.Context, err error) *refusal {
	switch {
	case errors.Is(err, errTooLarge):
		return refuse(addonauth.CodeFetchFailed, reasonTooLarge)
	case errors.Is(err, errEncoding):
		return refuse(addonauth.CodeFetchFailed, reasonEncoding)
	case ctx.Err() != nil:
		return refuse(addonauth.CodeFetchTimeout, "")
	}
	return refuse(addonauth.CodeFetchFailed, reasonConnect)
}

// readAnswer reads a body of up to a mebibyte. Some servers pack one though they were asked not to.
func readAnswer(resp *http.Response) ([]byte, error) {
	var from io.Reader = resp.Body
	switch encoding := strings.ToLower(resp.Header.Get("Content-Encoding")); encoding {
	case "", "identity":
	case "gzip":
		unpacked, err := gzip.NewReader(resp.Body)
		if err != nil {
			return nil, errEncoding
		}
		from = unpacked
		resp.Header.Del("Content-Encoding")
		resp.Header.Del("Content-Length")
	default:
		return nil, errEncoding
	}
	body, err := io.ReadAll(io.LimitReader(from, fetchAnswerMax+1))
	if err == nil && len(body) > fetchAnswerMax {
		return nil, errTooLarge
	}
	return body, err
}
