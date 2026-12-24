package provider

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"
)

const (
	// providerTimeout is how long one request may take. An item has 40 seconds, and the longest work on
	// one is two requests: a look for the invoice and a new one, the payment and its refund.
	providerTimeout = 15 * time.Second
	// wayBack is what the SDK's Fetch keeps of its context for the answer of the panel to arrive.
	wayBack = 500 * time.Millisecond
	// leastTime is with how much of the item left a request still goes. A provider that is cut off at once
	// may have made the invoice all the same.
	leastTime = time.Second
	// fetchesAtOnce is how many requests the panel makes for an addon at a time (net_fetch in
	// egress.yaml). The SDK holds to it too, but the wait there would be out of the 15 seconds.
	fetchesAtOnce = 8
)

// Request is a request to the provider. The panel puts the secrets named into the places the manifest
// gives them, so no key is in it.
type Request struct {
	Method  string
	URL     string
	Header  map[string]string
	Body    []byte
	Secrets []string
}

// Response is the provider's answer, whatever its status but a redirect. The panel has cut the values of
// the secrets out of it.
type Response struct {
	Status int
	Header http.Header
	Body   []byte
}

// Fetch has the panel send r to the provider, once: only a request the panel put off by its rate, which
// the provider has not seen, goes again. The error is an *Error; a redirect is one too, for whoever is
// at its other end would get the key.
func (c *Call) Fetch(ctx context.Context, r Request) (Response, error) {
	req, err := http.NewRequestWithContext(ctx, r.Method, r.URL, bytes.NewReader(r.Body))
	if err != nil {
		// The error is left out, as it quotes the address.
		return Response{}, &Error{Code: CodeMisconfigured, reason: errors.New("the request to the provider has a malformed method or address")}
	}
	for name, value := range r.Header {
		req.Header.Set(name, value)
	}
	select {
	case c.fetches <- struct{}{}:
		defer func() { <-c.fetches }()
	case <-ctx.Done():
		return Response{}, failureOf(ctx.Err())
	}
	if at, bounded := ctx.Deadline(); bounded && time.Until(at) < leastTime {
		return Response{}, ProviderUnavailable("the item has no time left for a request to the provider")
	}
	ctx, cancel := context.WithTimeout(ctx, providerTimeout+wayBack)
	defer cancel()
	resp, err := c.secrets.Fetch(req.WithContext(ctx), r.Secrets...)
	if err != nil {
		return Response{}, ofPanel(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	switch {
	case err != nil:
		return Response{}, failureOf(err)
	case resp.StatusCode/100 == http.StatusMultipleChoices/100:
		return Response{}, ProviderUnavailable(fmt.Sprintf("the provider answered with a redirect (HTTP %d)", resp.StatusCode))
	}
	return Response{Status: resp.StatusCode, Header: resp.Header, Body: body}, nil
}
