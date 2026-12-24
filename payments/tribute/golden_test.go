package main

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/getmikan/marketplace/internal/adapter"
	"github.com/getmikan/marketplace/internal/catalog"
)

var (
	goldenSettings = map[string]any{}
	goldenSecrets  = map[string]string{"api_key": apiKey}
	goldenIgnore   []string
)

func goldenProvider(m catalog.Manifest, hc *http.Client, log *slog.Logger, now func() time.Time) adapter.Provider {
	return newTribute("https://tribute.tg/api/v1", hc, m, log, now)
}

func goldenRefusals() []answer {
	refuse := func(status int, code string) answer {
		return reply(status, `{"error":"`+code+`","message":"in words"}`)
	}
	return []answer{
		refuse(http.StatusBadRequest, "error_bad_request"),
		refuse(http.StatusUnauthorized, "no_access"),
		refuse(http.StatusForbidden, "error_not_permitted"),
		refuse(http.StatusNotFound, "error_not_found"),
		refuse(http.StatusConflict, "Not a code"),
		reply(http.StatusUnprocessableEntity, `<html>Unprocessable</html>`),
		refuse(http.StatusTooManyRequests, "error_too_many_requests"),
		refuse(http.StatusInternalServerError, "error_internal"),
		reply(http.StatusBadGateway, `<html>Bad Gateway</html>`),
		reply(http.StatusOK, `<html>It works</html>`),
		unreachable(),
	}
}

// goldenShelf is what the account has: 11 and 12 are of one price, 14 to 16 pay no invoice.
var goldenShelf = []product{
	digital(11, 19900, "RUB", "approved"),
	digital(12, 19900, "rub", "approved"),
	digital(13, 49900, "RUB", "approved"),
	digital(14, 9900, "RUB", "pending"),
	digital(15, 29900, "RUB", "rejected"),
	{ID: 16, Type: "physical", Amount: 29900, Currency: "RUB", Status: "approved", Link: "https://t.me/tribute/app?startapp=p16"},
	{ID: 17, Type: "digital", Amount: 59900, Currency: "RUB", Status: "approved", WebLink: "https://web.tribute.tg/p/17"},
	digital(18, 500, "USD", "approved"),
}

func goldenJSON(v any) answer {
	raw, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return reply(http.StatusOK, string(raw))
}

func goldenPage(total int, rows ...product) answer {
	return goldenJSON(map[string]any{"rows": rows, "meta": map[string]any{"total": total}})
}

func goldenScenarios() []scenario {
	all := append(goldenChecks(), goldenInvoices()...)
	all = append(all, goldenStatuses()...)
	all = append(all, goldenWebhooks()...)
	return append(all, goldenPurchases()...)
}

func goldenChecks() []scenario {
	check := func(answers ...answer) step { return step{op: "check", body: map[string]any{}, answers: answers} }
	shelf := goldenPage(len(goldenShelf), goldenShelf...)
	all := []scenario{
		{name: "check", step: check(shelf)},
		{name: "check_no_products", step: check(goldenPage(0))},
		{name: "check_wrong_key", secrets: map[string]string{"api_key": "trb_another-key-for-tests"},
			step: check(reply(http.StatusUnauthorized, `{"error":"no_access","message":"Invalid API key"}`))},
	}
	for name, products := range map[string]string{"named": "12, 11,13", "unknown": "11,99", "pending": "14", "rejected": "15", "physical": "16"} {
		all = append(all, scenario{name: "check_products_" + name, settings: map[string]any{"products": products}, step: check(shelf)})
	}
	return append(all, each("check", check(), goldenRefusals()...)...)
}

func goldenOrder(payment, amount int64, currency string) map[string]any {
	return map[string]any{"payment_id": payment, "idempotency_key": fmt.Sprintf("mikan-%d", payment), "amount": amount, "currency": currency,
		"description": "VPN · Месяц", "return_url": "https://t.me/mikan_bot",
		"webhook_url": "https://panel.example.com/s9Hj/pay/addon/tribute/tok", "tg_id": buyer}
}

func goldenInvoices() []scenario {
	shelf := goldenPage(len(goldenShelf), goldenShelf...)
	invoice := func(amount int64, currency string, answers ...answer) step {
		return step{op: "invoice", body: goldenOrder(4217, amount, currency), answers: answers}
	}
	from := func(products string) map[string]any { return map[string]any{"products": products} }
	noBuyer := goldenOrder(4217, 19900, "RUB")
	delete(noBuyer, "tg_id")
	var many []product
	for i := range int64(150) {
		many = append(many, digital(1000+i, 100000+i, "RUB", "approved"))
	}
	all := []scenario{
		{name: "invoice", step: invoice(19900, "RUB", shelf)},
		{name: "invoice_named_products", settings: from("12,13"), step: invoice(19900, "RUB", shelf)},
		{name: "invoice_web_link", step: invoice(59900, "RUB", shelf)},
		{name: "invoice_usd", step: invoice(500, "USD", shelf)},
		{name: "invoice_second_page", step: invoice(100149, "RUB", goldenPage(150, many[:100]...), goldenPage(150, many[100:]...))},
		{name: "invoice_no_product", step: invoice(15000, "RUB", shelf)},
		{name: "invoice_no_product_pending", step: invoice(9900, "RUB", shelf)},
		{name: "invoice_no_product_rejected_or_physical", step: invoice(29900, "RUB", shelf)},
		{name: "invoice_no_product_named", settings: from("11"), step: invoice(49900, "RUB", shelf)},
		{name: "invoice_no_product_in_currency", step: invoice(19900, "EUR", shelf)},
		{name: "invoice_no_link", step: invoice(700, "RUB", goldenPage(1, product{ID: 19, Type: "digital", Amount: 700, Currency: "RUB", Status: "approved"}))},
		{name: "invoice_no_buyer", step: step{op: "invoice", body: noBuyer}},
		{name: "invoice_other_currency", step: invoice(19900, "GBP")},
		{name: "invoice_no_amount", step: invoice(0, "RUB")},
	}
	return append(all, each("invoice", invoice(19900, "RUB"), goldenRefusals()...)...)
}

func goldenStatus(id string, answers ...answer) step {
	return step{op: "status", body: map[string]any{"external_id": id}, answers: answers}
}

// goldenStatuses are of invoices the adapter does not know of: it has just started.
func goldenStatuses() []scenario {
	all := []scenario{
		{name: "status_learned", step: goldenStatus("11.7012345678.4217", goldenJSON(goldenShelf[0]))},
		{name: "status_learned_lowercase_currency", step: goldenStatus("12.7012345678.4217", goldenJSON(goldenShelf[1]))},
		{name: "status_learned_no_price", step: goldenStatus("11.7012345678.4217", reply(http.StatusOK, `{"id":11,"type":"digital"}`))},
		{name: "status_learned_another_product", step: goldenStatus("11.7012345678.4217", goldenJSON(goldenShelf[1]))},
		{name: "status_no_id", step: goldenStatus("")},
	}
	for name, id := range map[string]string{"one_part": "11", "two_parts": "11.7012345678", "four_parts": "11.7012345678.4217.1", "letters": "a.b.c",
		"zero": "11.0.4217", "too_long": "1234567890123456789.1.1", "path": "../11.1.1"} {
		all = append(all, scenario{name: "status_bad_id_" + name, step: goldenStatus(id)})
	}
	return append(all, each("status_learned", goldenStatus("11.7012345678.4217"), goldenRefusals()...)...)
}

func goldenNotice(body string, headers map[string][]string) step {
	return step{op: "webhook", body: notification("203.0.113.7", body, headers)}
}

// goldenSigned is a notification as Tribute sends it.
func goldenSigned(body string) step {
	return goldenNotice(body, map[string][]string{"Content-Type": {"application/json"}, "Trbt-Signature": {sign(apiKey, body)}})
}

// goldenWebhooks change nothing: they are forged, or of no purchase an invoice waits for.
func goldenWebhooks() []scenario {
	bought := purchase(11, 78901, buyer)
	all := []scenario{
		{name: "webhook_not_json", step: goldenSigned(`not json`)},
		{name: "webhook_empty", step: goldenSigned(``)},
		{name: "webhook_list", step: goldenSigned(`[1,2]`)},
		{name: "webhook_no_name", step: goldenSigned(`{}`)},
		{name: "webhook_no_product", step: goldenSigned(`{"name":"new_digital_product","payload":{"purchase_id":5}}`)},
		{name: "webhook_donation", step: goldenSigned(`{"name":"new_donation","payload":{"donation_request_id":3,"amount":19900,"currency":"rub","telegram_user_id":7012345678}}`)},
		{name: "webhook_subscription", step: goldenSigned(`{"name":"new_subscription","payload":{"subscription_id":3,"price":19900,"amount":17910,"currency":"rub","telegram_user_id":7012345678}}`)},
		{name: "webhook_refund", step: goldenSigned(`{"name":"digital_product_refunded","payload":{"product_id":11,"purchase_id":78901,"telegram_user_id":7012345678}}`)},
		{name: "webhook_physical_order", step: goldenSigned(`{"name":"physical_order_created","payload":{"order_id":3,"total":19900,"currency":"rub","telegram_user_id":7012345678}}`)},
		{name: "webhook_no_buyer", step: goldenSigned(`{"name":"new_digital_product","payload":{"product_id":11,"purchase_id":78904}}`)},
		{name: "webhook_null_buyer", step: goldenSigned(`{"name":"new_digital_product","payload":{"product_id":11,"purchase_id":78905,"telegram_user_id":null}}`)},
		{name: "webhook_product_not_named", settings: map[string]any{"products": "12"}, step: goldenSigned(bought)},
		{name: "webhook_no_invoice", step: goldenSigned(bought)},
		{name: "after_warmup/webhook_no_invoice", uptime: warmup, step: goldenSigned(bought)},
	}
	for name, headers := range map[string]map[string][]string{
		"no_signature":   {},
		"key":            {"Trbt-Signature": {sign("trb_other", bought)}},
		"not_hex":        {"Trbt-Signature": {"zz"}},
		"body":           {"Trbt-Signature": {sign(apiKey, bought+" ")}},
		"half_signature": {"Trbt-Signature": {sign(apiKey, bought)[:32]}},
		"other_header":   {"X-Signature": {sign(apiKey, bought)}},
	} {
		all = append(all, scenario{name: "webhook_forged_" + name, step: goldenNotice(bought, headers)})
	}
	return all
}

// goldenPurchases are what a purchase does to the invoices, step by step.
func goldenPurchases() []scenario {
	shelf := goldenPage(len(goldenShelf), goldenShelf...)
	opened := func(payment int64) step {
		return step{op: "invoice", body: goldenOrder(payment, 19900, "RUB"), answers: []answer{shelf}}
	}
	friend := opened(12)
	friend.body = with(friend.body, "tg_id", int64(555))
	const ext = "11.7012345678.4217"
	price, gone := goldenJSON(goldenShelf[0]), reply(http.StatusNotFound, `{"error":"error_not_found","message":"Product not found"}`)
	notice := purchase(11, 78901, buyer)
	bought := goldenSigned(notice)
	paid := []step{opened(4217), bought}
	learned := []step{goldenStatus(ext, reply(http.StatusInternalServerError, `{}`)), bought}
	all := []scenario{
		{name: "purchase_pending", before: []step{opened(4217)}, step: goldenStatus(ext)},
		{name: "purchase_paid", before: paid, step: goldenStatus(ext, price)},
		{name: "purchase_told_again", before: paid, step: bought},
		{name: "purchase_after_retried_invoice", before: []step{opened(4217), opened(4217), bought}, step: goldenStatus(ext, price)},
		{name: "purchase_uppercase_signature", before: []step{opened(4217)},
			step: goldenNotice(notice, map[string][]string{"Trbt-Signature": {strings.ToUpper(sign(apiKey, notice))}})},
		{name: "purchase_in_camel_case", before: []step{opened(4217)},
			step: goldenSigned(`{"name":"newDigitalProduct","payload":{"product_id":"11","purchase_id":"5","telegram_user_id":"7012345678"}}`)},
		{name: "purchase_price_changed", before: paid, step: goldenStatus(ext, goldenJSON(digital(11, 14900, "RUB", "approved")))},
		{name: "purchase_product_gone", before: paid, step: goldenStatus(ext, gone)},
		{name: "purchase_before_invoice_learned", before: []step{bought, goldenStatus(ext, price), goldenStatus(ext), bought}, step: goldenStatus(ext, price)},
		{name: "purchase_learned_without_price", before: learned, step: goldenStatus(ext, price)},
		{name: "purchase_learned_without_price_gone", before: learned, step: goldenStatus(ext, gone)},
		{name: "purchase_forged", before: []step{opened(4217), goldenNotice(notice, map[string][]string{"Trbt-Signature": {sign("trb_other", notice)}})},
			step: goldenStatus(ext)},
		{name: "after_warmup/purchase_by_another_buyer", uptime: warmup, before: []step{opened(4217), goldenSigned(purchase(11, 78902, 555))}, step: goldenStatus(ext)},
		{name: "after_warmup/purchase_of_another_product", uptime: warmup, before: []step{opened(4217), goldenSigned(purchase(13, 78903, buyer))}, step: goldenStatus(ext)},
		// Two purchases pay two invoices, the newest first; the third finds none.
		{name: "after_warmup/purchases_one_each", uptime: warmup, before: []step{opened(10), opened(11), friend,
			goldenSigned(purchase(11, 100, buyer)), goldenSigned(purchase(11, 101, buyer)), goldenSigned(purchase(11, 102, buyer)),
			goldenStatus("11.7012345678.10", price), goldenStatus("11.7012345678.11", price)}, step: goldenStatus("11.555.12")},
	}
	for _, s := range each("purchase_paid", goldenStatus(ext), goldenRefusals()...) {
		if s.name == "purchase_paid_http_404" {
			continue // purchase_product_gone
		}
		s.before = paid
		all = append(all, s)
	}
	return all
}
