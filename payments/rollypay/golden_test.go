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
	goldenSettings = map[string]any{}
	goldenSecrets  = map[string]string{"api_key": apiKey, "signing_secret": signer}
	goldenIgnore   = []string{"X-Nonce"}
)

func goldenProvider(m catalog.Manifest, hc *http.Client, _ *slog.Logger, _ func() time.Time) adapter.Provider {
	return &rollyPay{api: "https://rollypay.io/api/v1", hc: hc, manifest: m}
}

// goldenRefusals are RollyPay's refusals but 409, after which the payment of an order is looked up.
func goldenRefusals() []answer {
	return []answer{
		reply(http.StatusBadRequest, `{"error":"in words"}`),
		reply(http.StatusUnauthorized, `{"error":"invalid key or nonce already used"}`),
		reply(http.StatusForbidden, `{"error":"in words"}`),
		reply(http.StatusNotFound, `{"error":"not found"}`),
		reply(http.StatusUnprocessableEntity, `{"error":"in words"}`),
		reply(http.StatusTooManyRequests, `{"error":"in words"}`),
		reply(http.StatusInternalServerError, `{"error":"in words"}`),
		reply(http.StatusBadGateway, `<html>Bad Gateway</html>`),
		reply(http.StatusOK, `<html>It works</html>`),
		unreachable(),
	}
}

func goldenPay(order, status, amount, currency string) string {
	return `{"payment_id":"` + payID + `","order_id":"` + order + `","status":"` + status + `","pay_url":"https://pay.rollypay.io/pay/tok_1","amount":` + amount +
		`,"payment_currency":"` + currency + `"}`
}

func goldenScenarios() []scenario {
	check := func(answers ...answer) step { return step{op: "check", body: map[string]any{}, answers: answers} }
	conflict := reply(http.StatusConflict, `{"error":"in words"}`)
	all := []scenario{
		{name: "check", step: check(reply(http.StatusOK, `[{"id":"d290f1ee-6c54-4b01-90e6-d701748f0851"}]`))},
		{name: "check_test", settings: map[string]any{"test": true}, step: check(reply(http.StatusOK, `[{"id":"d290f1ee-6c54-4b01-90e6-d701748f0851"}]`))},
		{name: "check_no_terminals", step: check(reply(http.StatusOK, `[]`))},
		{name: "check_terminal_without_id", step: check(reply(http.StatusOK, `[{}]`))},
		{name: "check_wrong_key", secrets: map[string]string{"api_key": "rpk_live_another-key-for-tests", "signing_secret": signer},
			step: check(reply(http.StatusUnauthorized, `{"error":"invalid key or nonce already used"}`))},
	}
	all = append(all, each("check", check(), append(goldenRefusals(), conflict)...)...)
	all = append(all, goldenInvoices(conflict)...)
	all = append(all, goldenStatuses(conflict)...)
	return append(all, goldenWebhooks()...)
}

func goldenInvoices(conflict answer) []scenario {
	order := map[string]any{"payment_id": 4217, "idempotency_key": "mikan-4217", "amount": 19900, "currency": "RUB", "description": "VPN · Месяц",
		"return_url": "https://panel.example.com/tg", "webhook_url": "https://panel.example.com/s9Hj/pay/addon/rollypay/tok"}
	invoice := func(body map[string]any, answers ...answer) step {
		return step{op: "invoice", body: body, answers: answers}
	}
	opened := reply(http.StatusOK, goldenPay("mikan-4217", "created", `"199.00"`, "RUB"))
	// found is the order looked up after a 409.
	found := func(body string) step { return invoice(order, conflict, reply(http.StatusOK, body)) }
	list := func(status string) string { return `[` + goldenPay("mikan-4217", status, `"199.00"`, "RUB") + `]` }
	all := []scenario{
		{name: "invoice", step: invoice(order, opened)},
		{name: "invoice_no_description", step: invoice(with(order, "description", " "), opened)},
		{name: "invoice_long_description", step: invoice(with(order, "description", strings.Repeat("Месяц <1&2> ", 30)), opened)},
		{name: "invoice_no_return_url", step: invoice(with(order, "return_url", ""), opened)},
		{name: "invoice_other_currency", step: invoice(with(order, "currency", "USD"))},
		{name: "invoice_no_amount", step: invoice(with(order, "amount", 0))},
		{name: "invoice_test", settings: map[string]any{"method": "sbp", "test": true}, step: invoice(order, opened)},
		{name: "invoice_no_link", step: invoice(order, reply(http.StatusOK, `{"payment_id":"`+payID+`","status":"created"}`))},
		{name: "invoice_http_link", step: invoice(order, reply(http.StatusOK, `{"payment_id":"`+payID+`","pay_url":"http://pay.rollypay.io/pay/tok_1"}`))},
		{name: "invoice_odd_id", step: invoice(order, reply(http.StatusOK, `{"payment_id":"../1","pay_url":"https://pay.rollypay.io/pay/tok_1"}`))},

		{name: "invoice_again", step: found(list("created"))},
		{name: "invoice_again_wrapped", step: found(`{"data":` + list("created") + `,"total":1}`)},
		{name: "invoice_again_processing", step: found(list("processing"))},
		{name: "invoice_again_paid", step: found(list("paid"))},
		{name: "invoice_again_expired", step: found(list("expired"))},
		{name: "invoice_again_none", step: found(`[]`)},
		{name: "invoice_again_another_order", step: found(`[` + goldenPay("mikan-42", "created", `"199.00"`, "RUB") + `]`)},
		{name: "invoice_again_test", settings: map[string]any{"test": true}, step: found(list("created"))},
	}
	for _, method := range []string{"sbp", "card", "intl_card", "crypto"} {
		all = append(all, scenario{name: "invoice_method_" + method, settings: map[string]any{"method": method}, step: invoice(order, opened)})
	}
	all = append(all, each("invoice_again", invoice(order, conflict), append(goldenRefusals(), conflict)...)...)
	return append(all, each("invoice", invoice(order), goldenRefusals()...)...)
}

func goldenStatuses(conflict answer) []scenario {
	status := func(id string, answers ...answer) step {
		return step{op: "status", body: map[string]any{"external_id": id}, answers: answers}
	}
	of := func(status, amount, currency string) answer {
		return reply(http.StatusOK, goldenPay("mikan-4217", status, amount, currency))
	}
	all := []scenario{
		{name: "status_test", settings: map[string]any{"test": true}, step: status(payID, of("paid", `"199.00"`, "RUB"))},
		{name: "status_eight_decimals", step: status(payID, of("paid", `"199.00000000"`, "RUB"))},
		{name: "status_amount_number", step: status(payID, of("paid", `199.50`, "RUB"))},
		{name: "status_fraction_of_kopeck", step: status(payID, of("paid", `"199.00100000"`, "RUB"))},
		{name: "status_no_currency", step: status(payID, of("paid", `"199.00"`, ""))},
		{name: "status_bad_id", step: status("../balance")},
		{name: "status_no_id", step: status("")},
	}
	for _, word := range []string{"created", "processing", "paid", "expired", "canceled", "chargeback", "refunded", "unknown_word"} {
		all = append(all, scenario{name: "status_" + word, step: status(payID, of(word, `"199.00"`, "RUB"))})
	}
	return append(all, each("status", status(payID), append(goldenRefusals(), conflict)...)...)
}

func goldenWebhooks() []scenario {
	const ts = "1767225600"
	webhook := func(body string, headers map[string][]string) step {
		return step{op: "webhook", body: notification("203.0.113.5", body, headers)}
	}
	signed := func(secret, body string) map[string][]string {
		return map[string][]string{"Content-Type": {"application/json"}, "X-Timestamp": {ts}, "X-Signature": {sign(secret, ts, body)}}
	}
	genuine := func(body string) step { return webhook(body, signed(signer, body)) }
	paid := `{"event_type":"payment.paid","payment_id":"` + payID + `","order_id":"mikan-4217","status":"paid","amount":"199.00","currency":"RUB"}`
	return []scenario{
		{name: "webhook_paid", step: genuine(paid)},
		{name: "webhook_expired", step: genuine(strings.Replace(paid, "payment.paid", "payment.expired", 1))},
		{name: "webhook_not_json", step: genuine(`not json`)},
		{name: "webhook_empty", step: genuine(``)},
		{name: "webhook_no_event", step: genuine(`{"payment_id":"` + payID + `"}`)},
		{name: "webhook_odd_id", step: genuine(`{"event_type":"payment.paid","payment_id":"../x"}`)},
		{name: "webhook_forged_secret", step: webhook(paid, signed("guess", paid))},
		{name: "webhook_forged_api_key", step: webhook(paid, signed(apiKey, paid))},
		{name: "webhook_forged_body", step: webhook(paid, signed(signer, paid+" "))},
		{name: "webhook_forged_time", step: webhook(paid, map[string][]string{"X-Timestamp": {"1767225601"}, "X-Signature": {sign(signer, ts, paid)}})},
		{name: "webhook_forged_no_signature", step: webhook(paid, map[string][]string{"X-Timestamp": {ts}})},
		{name: "webhook_forged_no_time", step: webhook(paid, map[string][]string{"X-Signature": {sign(signer, ts, paid)}})},
		{name: "webhook_forged_not_hex", step: webhook(paid, map[string][]string{"X-Timestamp": {ts}, "X-Signature": {"zz"}})},
		{name: "webhook_forged_key_as_signature", step: webhook(paid, map[string][]string{"X-Timestamp": {ts}, "X-Signature": {apiKey}})},
		{name: "webhook_forged_no_headers", step: webhook(paid, map[string][]string{})},
	}
}
