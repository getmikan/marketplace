package main

import (
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/getmikan/marketplace/internal/adapter"
	"github.com/getmikan/marketplace/internal/catalog"
)

var (
	goldenSettings = map[string]any{"merchant_id": merchant}
	goldenSecrets  = map[string]string{"secret": secret}
	goldenIgnore   []string
)

func goldenProvider(m catalog.Manifest, hc *http.Client, _ *slog.Logger, _ func() time.Time) adapter.Provider {
	return &platega{api: "https://app.platega.io", hc: hc, manifest: m}
}

// goldenRefusals are Platega's refusals but 404, which is a good answer to a check.
func goldenRefusals() []answer {
	return []answer{
		reply(http.StatusBadRequest, `{"message":"in words"}`),
		reply(http.StatusUnauthorized, ``),
		reply(http.StatusForbidden, ``),
		reply(http.StatusConflict, `{"message":"in words"}`),
		reply(http.StatusUnprocessableEntity, `{"message":"in words"}`),
		reply(http.StatusTooManyRequests, ``),
		reply(http.StatusInternalServerError, ``),
		reply(http.StatusBadGateway, `<html>Bad Gateway</html>`),
		unreachable(),
	}
}

func goldenScenarios() []scenario {
	check := func(answers ...answer) step { return step{op: "check", body: map[string]any{}, answers: answers} }
	all := []scenario{
		{name: "check", step: check(reply(http.StatusNotFound, ``))},
		{name: "check_found", step: check(reply(http.StatusOK, `{}`))},
		{name: "check_wrong_key", secrets: map[string]string{"secret": "another-secret-for-tests"}, step: check(reply(http.StatusUnauthorized, ``))},
	}
	all = append(all, each("check", check(), goldenRefusals()...)...)
	all = append(all, goldenInvoices()...)
	all = append(all, goldenStatuses()...)
	return append(all, goldenWebhooks()...)
}

func goldenInvoices() []scenario {
	order := map[string]any{"payment_id": 4217, "idempotency_key": "mikan-4217", "amount": 19900, "currency": "RUB", "description": "VPN · Месяц",
		"return_url": "https://panel.example.com/tg", "webhook_url": "https://panel.example.com/s9Hj/pay/addon/platega/tok"}
	invoice := func(body map[string]any, answers ...answer) step {
		return step{op: "invoice", body: body, answers: answers}
	}
	opened := reply(http.StatusOK, `{"transactionId":"`+txID+`","status":"PENDING","url":"https://pay.platega.io/?id=`+txID+`"}`)
	all := []scenario{
		{name: "invoice", step: invoice(order, opened)},
		{name: "invoice_kopecks", step: invoice(with(order, "amount", 5), opened)},
		{name: "invoice_no_description", step: invoice(with(order, "description", " "), opened)},
		{name: "invoice_long_description", step: invoice(with(order, "description", strings.Repeat("Месяц <1&2> ", 30)), opened)},
		{name: "invoice_redirect_link", step: invoice(order, reply(http.StatusOK, `{"transactionId":"`+txID+`","redirect":"https://pay.platega.io/?id=`+txID+`"}`))},
		{name: "invoice_no_link", step: invoice(order, reply(http.StatusOK, `{"transactionId":"`+txID+`"}`))},
		{name: "invoice_http_link", step: invoice(order, reply(http.StatusOK, `{"transactionId":"`+txID+`","url":"http://pay.platega.io/"}`))},
		{name: "invoice_odd_id", step: invoice(order, reply(http.StatusOK, `{"transactionId":"17","url":"https://pay.platega.io/?id=17"}`))},
		{name: "invoice_no_return_url", step: invoice(with(order, "return_url", ""))},
		{name: "invoice_other_currency", step: invoice(with(order, "currency", "USD"))},
		{name: "invoice_no_amount", step: invoice(with(order, "amount", 0))},
	}
	for _, method := range []string{"2", "3", "11", "12", "13", "14"} {
		all = append(all, scenario{name: "invoice_method_" + method, settings: with(goldenSettings, "method", method), step: invoice(order, opened)})
	}
	return append(all, each("invoice", invoice(order), append(goldenRefusals(), reply(http.StatusNotFound, ``), reply(http.StatusOK, `<html>It works</html>`))...)...)
}

func goldenStatuses() []scenario {
	transaction := func(status, amount, currency string) answer {
		return reply(http.StatusOK, `{"id":"`+txID+`","status":"`+status+`","paymentDetails":{"amount":`+amount+`,"currency":"`+currency+`"},"payload":"mikan-4217"}`)
	}
	status := func(id string, answers ...answer) step {
		return step{op: "status", body: map[string]any{"external_id": id}, answers: answers}
	}
	return append([]scenario{
		{name: "status_pending", step: status(txID, transaction("PENDING", "199", "RUB"))},
		{name: "status_confirmed", step: status(txID, transaction("CONFIRMED", "199", "RUB"))},
		{name: "status_canceled", step: status(txID, transaction("CANCELED", "199", "RUB"))},
		{name: "status_chargebacked", step: status(txID, transaction("CHARGEBACKED", "199", "RUB"))},
		{name: "status_unknown_word", step: status(txID, transaction("NEW", "199", "RUB"))},
		{name: "status_one_decimal", step: status(txID, transaction("CONFIRMED", "199.5", "RUB"))},
		{name: "status_sixteen_decimals", step: status(txID, transaction("CONFIRMED", "177.4500000000000000", "RUB"))},
		{name: "status_fraction_of_kopeck", step: status(txID, transaction("CONFIRMED", "177.4510000000000000", "RUB"))},
		{name: "status_no_currency", step: status(txID, transaction("CONFIRMED", "199", ""))},
		{name: "status_no_amount", step: status(txID, reply(http.StatusOK, `{"id":"`+txID+`","status":"CONFIRMED"}`))},
		{name: "status_bad_id", step: status("../etc")},
		{name: "status_no_id", step: status("")},
	}, each("status", status(txID), append(goldenRefusals(), reply(http.StatusNotFound, ``), reply(http.StatusOK, `<html>It works</html>`))...)...)
}

func goldenWebhooks() []scenario {
	webhook := func(merchant, secret, body string) step {
		headers := map[string][]string{"Content-Type": {"application/json"}}
		if merchant != "" {
			headers["X-Merchantid"] = []string{merchant}
		}
		if secret != "" {
			headers["X-Secret"] = []string{secret}
		}
		return step{op: "webhook", body: notification("203.0.113.5", body, headers)}
	}
	confirmed := `{"id":"` + txID + `","amount":199,"currency":"RUB","status":"CONFIRMED","paymentMethod":2}`
	return []scenario{
		{name: "webhook_confirmed", step: webhook(merchant, secret, confirmed)},
		{name: "webhook_canceled", step: webhook(merchant, secret, strings.Replace(confirmed, "CONFIRMED", "CANCELED", 1))},
		{name: "webhook_not_json", step: webhook(merchant, secret, `not json`)},
		{name: "webhook_empty", step: webhook(merchant, secret, ``)},
		{name: "webhook_no_status", step: webhook(merchant, secret, `{"id":"`+txID+`"}`)},
		{name: "webhook_odd_id", step: webhook(merchant, secret, `{"id":"x","status":"CONFIRMED"}`)},
		{name: "webhook_forged_secret", step: webhook(merchant, "guess", confirmed)},
		{name: "webhook_forged_merchant", step: webhook("other", secret, confirmed)},
		{name: "webhook_forged_no_secret", step: webhook(merchant, "", confirmed)},
		{name: "webhook_forged_no_merchant", step: webhook("", secret, confirmed)},
		{name: "webhook_forged_no_headers", step: webhook("", "", confirmed)},
	}
}
