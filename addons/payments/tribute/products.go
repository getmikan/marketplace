package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/getmikan/marketplace/addons/internal/provider"
)

const (
	apiURL = "https://tribute.tg/api/v1"
	// apiKey is the name of the secret: the panel puts it into Api-Key and checks signatures by it.
	apiKey = "api_key"
	// pageSize and maxPages bound a listing of the products: 2000 of them.
	pageSize = 100
	maxPages = 20
)

var (
	// refusalCodes are the codes Tribute answers a refusal with: error_not_found, no_access.
	refusalCodes = regexp.MustCompile(`^[a-z_]{1,40}$`)
	currencies   = regexp.MustCompile(`^[A-Za-z]{3}$`)
)

// product is a product as GET /products and GET /products/{id} give it.
type product struct {
	ID       int64  `json:"id"`
	Type     string `json:"type"`     // digital | custom | physical
	Amount   int64  `json:"amount"`   // the price, in hundredths
	Currency string `json:"currency"` // USD, EUR or RUB, in either case
	Status   string `json:"status"`   // pending | approved | rejected
	Link     string `json:"link"`     // in Telegram: https://t.me/tribute/app?startapp=p<id>
	WebLink  string `json:"webLink"`  // in a browser: https://web.tribute.tg/p/<id>
}

// forSale: a buyer can pay for it now.
func (p product) forSale() bool { return p.Type == "digital" && p.Status == "approved" }

// unpaid is the entry of an invoice for p at its price now.
func (p product) unpaid() entry {
	return entry{Amount: p.Amount, Currency: strings.ToUpper(p.Currency)}
}

// page is where the buyer pays for p, "" when Tribute gave no address.
func (p product) page() string {
	for _, link := range []string{p.Link, p.WebLink} {
		if u, err := url.Parse(link); err == nil && u.Scheme == "https" && u.Host != "" {
			return link
		}
	}
	return ""
}

// ask sends one GET with the key.
func ask(ctx context.Context, c *provider.Call, path string, query url.Values, into any) error {
	address := apiURL + path
	if len(query) > 0 {
		address += "?" + query.Encode()
	}
	resp, err := c.Fetch(ctx, provider.Request{Method: http.MethodGet, URL: address, Header: map[string]string{"Accept": "application/json"}, Secrets: []string{apiKey}})
	if err != nil {
		return err
	}
	if resp.Status/100 != 2 {
		return refusalOf(resp)
	}
	if json.Unmarshal(resp.Body, into) != nil {
		return provider.ProviderUnavailable("Tribute gave an unexpected answer")
	}
	return nil
}

func refusalOf(resp provider.Response) error {
	switch {
	case resp.Status == http.StatusUnauthorized:
		return provider.BadCredentials("Tribute refused the API key").At(apiKey, nil)
	case resp.Status == http.StatusNotFound:
		return provider.NotFound("Tribute has no such product")
	case resp.Status == http.StatusTooManyRequests || resp.Status >= http.StatusInternalServerError:
		return provider.ProviderUnavailable(fmt.Sprintf("Tribute answered HTTP %d", resp.Status))
	}
	// {"error": "error_not_permitted", "message": "..."}: only the code is passed on.
	var said struct {
		Error string `json:"error"`
	}
	code := "http_" + strconv.Itoa(resp.Status)
	if json.Unmarshal(resp.Body, &said) == nil && refusalCodes.MatchString(said.Error) {
		code = strings.TrimPrefix(said.Error, "error_")
	}
	return provider.Refused("tribute_"+code, fmt.Sprintf("Tribute refused the request (HTTP %d, %s)", resp.Status, code))
}

// listProducts lists the account's digital products, page by page.
func listProducts(ctx context.Context, c *provider.Call) ([]product, error) {
	var all []product
	for page := 1; page <= maxPages; page++ {
		var res struct {
			Rows []product `json:"rows"`
			Meta struct {
				Total int `json:"total"`
			} `json:"meta"`
		}
		query := url.Values{"type": {"digital"}, "page": {strconv.Itoa(page)}, "size": {strconv.Itoa(pageSize)}}
		if err := ask(ctx, c, "/products", query, &res); err != nil {
			return nil, err
		}
		all = append(all, res.Rows...)
		if len(res.Rows) < pageSize || len(all) >= res.Meta.Total {
			break
		}
	}
	return all, nil
}

// readProduct reads one product: its price now.
func readProduct(ctx context.Context, c *provider.Call, id int64) (product, error) {
	var p product
	if err := ask(ctx, c, "/products/"+strconv.FormatInt(id, 10), nil, &p); err != nil {
		return product{}, err
	}
	if p.ID != id || p.Amount <= 0 || !currencies.MatchString(p.Currency) {
		return product{}, provider.ProviderUnavailable("Tribute gave a product without a price")
	}
	return p, nil
}

// named are the products the admin lets the panel sell, nil for any.
func named(s provider.Settings) map[int64]bool {
	list := strings.TrimSpace(s.String("products"))
	if list == "" {
		return nil
	}
	ids := map[int64]bool{}
	for field := range strings.SplitSeq(list, ",") {
		if id, err := strconv.ParseInt(strings.TrimSpace(field), 10, 64); err == nil && id > 0 {
			ids[id] = true
		}
	}
	return ids
}

// pick is the product an invoice is paid with: for sale at the price of the invoice, among the named
// ones if there are any; the oldest of several.
func pick(products []product, ids map[int64]bool, price provider.Money) (product, bool) {
	var best product
	found := false
	for _, p := range products {
		if !p.forSale() || p.Amount != price.Minor || !strings.EqualFold(p.Currency, price.Currency) || ids != nil && !ids[p.ID] {
			continue
		}
		if !found || p.ID < best.ID {
			best, found = p, true
		}
	}
	return best, found
}
