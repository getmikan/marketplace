package main

import (
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/getmikan/marketplace/internal/adapter"
	"github.com/getmikan/marketplace/internal/catalog"
)

const goldenPayment = "2f1c0000-000f-5000-8000-000000000001"

var (
	goldenSettings = map[string]any{"shop_id": shopID}
	goldenSecrets  = map[string]string{"secret_key": ykSecret}
	goldenIgnore   []string
)

func goldenProvider(m catalog.Manifest, hc *http.Client, _ *slog.Logger, _ func() time.Time) adapter.Provider {
	return &yooKassa{api: "https://api.yookassa.ru/v3", hc: hc, manifest: m}
}

func goldenPaid(status, value, currency string) answer {
	return reply(http.StatusOK, `{"id":"`+goldenPayment+`","status":"`+status+`","amount":{"value":"`+value+`","currency":"`+currency+`"},`+
		`"confirmation":{"type":"redirect","confirmation_url":"https://yoomoney.ru/checkout/payments/v2/contract?orderId=`+goldenPayment+`"},`+
		`"created_at":"2026-12-24T10:00:00.000Z","paid":false,"refundable":false,"test":false}`)
}

func goldenScenarios() []scenario {
	refuse := func(status int, code string) answer {
		return reply(status, `{"type":"error","id":"ab5a11cd-13cc-4e33-af8b-75a74e18dd09","code":"`+code+`","description":"in words"}`)
	}
	refusals := []answer{
		refuse(http.StatusUnauthorized, "invalid_credentials"),
		refuse(http.StatusForbidden, "forbidden"),
		refuse(http.StatusNotFound, "not_found"),
		refuse(http.StatusConflict, "idempotence_key_reused"),
		reply(http.StatusUnprocessableEntity, `{}`),
		refuse(http.StatusTooManyRequests, "too_many_requests"),
		refuse(http.StatusInternalServerError, "internal_server_error"),
		reply(http.StatusBadGateway, `<html>Bad Gateway</html>`),
		reply(http.StatusOK, `<html>It works</html>`),
		unreachable(),
	}
	check := step{op: "check", body: map[string]any{}}
	vat := map[string]any{"shop_id": shopID, "receipt_vat_code": "6"}
	order := map[string]any{"payment_id": 4217, "idempotency_key": "mikan-4217", "amount": money{19900, "RUB", 2}, "description": "VPN · Месяц",
		"return_url": "https://panel.example.com/tg", "webhook_url": "https://panel.example.com/s9Hj/pay/addon/yookassa/tok"}
	invoice := func(body map[string]any, answers ...answer) step {
		return step{op: "invoice", body: body, answers: answers}
	}
	opened := goldenPaid("pending", "199.00", "RUB")
	status := func(id string, answers ...answer) step {
		return step{op: "status", body: map[string]any{"external_id": id}, answers: answers}
	}
	webhook := func(ip, body string) step {
		return step{op: "webhook", body: notification(ip, body, map[string][]string{"Content-Type": {"application/json"}}, nil)}
	}
	paid := `{"type":"notification","event":"payment.succeeded","object":{"id":"` + goldenPayment + `","status":"succeeded"}}`
	refund := func(id string, minor int64, answers ...answer) step {
		return step{op: "refund", answers: answers, body: map[string]any{"external_id": id, "amount": money{minor, "RUB", 2}, "idempotency_key": "mikan-refund-4217"}}
	}
	succeeded := goldenPaid("succeeded", "199.00", "RUB")
	refunded := func(status string) answer { return reply(http.StatusOK, `{"id":"rf-1","status":"`+status+`"}`) }

	all := []scenario{
		{name: "check", step: step{op: "check", body: map[string]any{}, answers: []answer{reply(http.StatusOK, `{"account_id":"123456","status":"enabled","test":false}`)}}},
		{name: "check_wrong_key", secrets: map[string]string{"secret_key": "live_another-key-for-tests"},
			step: step{op: "check", body: map[string]any{}, answers: refusals[:1]}},
		{name: "check_names_parameter", step: step{op: "check", body: map[string]any{}, answers: []answer{
			reply(http.StatusBadRequest, `{"type":"error","code":"invalid_request","parameter":"receipt","description":"Receipt is missing"}`)}}},
		{name: "check_odd_error", step: step{op: "check", body: map[string]any{}, answers: []answer{
			reply(http.StatusBadRequest, `{"type":"error","code":"Not a code","parameter":"no parameter"}`)}}},

		{name: "invoice", step: invoice(order, opened)},
		{name: "invoice_kopecks", step: invoice(with(order, "amount", money{50, "RUB", 2}), goldenPaid("pending", "0.50", "RUB"))},
		{name: "invoice_no_description", step: invoice(with(order, "description", ""), opened)},
		{name: "invoice_long_description", step: invoice(with(order, "description", strings.Repeat("Месяц <1&2> ", 20)), opened)},
		{name: "invoice_receipt", settings: vat, step: invoice(with(order, "receipt_email", "buyer@example.com"), opened)},
		{name: "invoice_receipt_no_description", settings: vat,
			step: invoice(with(order, "receipt_email", "buyer@example.com", "description", ""), opened)},
		{name: "invoice_receipt_no_email", settings: vat, step: invoice(order, opened)},
		{name: "invoice_receipt_no_vat", step: invoice(with(order, "receipt_email", "buyer@example.com"), opened)},
		{name: "invoice_receipt_required", step: invoice(order,
			reply(http.StatusBadRequest, `{"type":"error","code":"invalid_request","parameter":"receipt","description":"Receipt is missing"}`))},
		{name: "invoice_no_return_url", step: invoice(with(order, "return_url", ""))},
		{name: "invoice_other_currency", step: invoice(with(order, "amount", money{19900, "USD", 2}))},
		{name: "invoice_no_amount", step: invoice(with(order, "amount", money{0, "RUB", 2}))},
		{name: "invoice_no_link", step: invoice(order, reply(http.StatusOK, `{"id":"`+goldenPayment+`","status":"pending"}`))},

		{name: "status_pending", step: status(goldenPayment, opened)},
		{name: "status_waiting_for_capture", step: status(goldenPayment, goldenPaid("waiting_for_capture", "199.00", "RUB"))},
		{name: "status_succeeded", step: status(goldenPayment, succeeded)},
		{name: "status_canceled", step: status(goldenPayment, goldenPaid("canceled", "199.00", "RUB"))},
		{name: "status_unknown_word", step: status(goldenPayment, goldenPaid("new_word", "199.00", "RUB"))},
		{name: "status_fraction_of_kopeck", step: status(goldenPayment, goldenPaid("succeeded", "199.999", "RUB"))},
		{name: "status_no_currency", step: status(goldenPayment, goldenPaid("succeeded", "199.00", ""))},
		{name: "status_another_payment", step: status("2f1c0000-000f-5000-8000-000000000002", succeeded)},
		{name: "status_bad_id", step: status("../me")},
		{name: "status_no_id", step: status("")},

		{name: "webhook_canceled", step: webhook("185.71.76.10", strings.ReplaceAll(paid, "succeeded", "canceled"))},
		{name: "webhook_refund", step: webhook("185.71.76.10", `{"type":"notification","event":"refund.succeeded","object":{"id":"rf-1","payment_id":"`+goldenPayment+`"}}`)},
		{name: "webhook_not_json", step: webhook("185.71.76.10", `not json`)},
		{name: "webhook_no_payment", step: webhook("185.71.76.10", `{"type":"notification","event":"payment.succeeded","object":{}}`)},
		{name: "webhook_empty", step: webhook("185.71.76.10", ``)},

		{name: "refund", step: refund(goldenPayment, 19900, succeeded, refunded("succeeded"))},
		{name: "refund_part", step: refund(goldenPayment, 10050, succeeded, refunded("pending"))},
		{name: "refund_canceled", step: refund(goldenPayment, 19900, succeeded, refunded("canceled"))},
		{name: "refund_unknown_payment", step: refund(goldenPayment, 19900, refusals[2])},
		{name: "refund_bad_id", step: refund("../me", 19900)},
		{name: "refund_no_amount", step: refund(goldenPayment, 0)},
	}
	for name, ip := range map[string]string{"v4": "185.71.76.10", "one_address": "77.75.156.11", "v4_in_v6": "::ffff:185.71.77.5", "v6": "2a02:5180::1"} {
		all = append(all, scenario{name: "webhook_from_" + name, step: webhook(ip, paid)})
	}
	for name, ip := range map[string]string{"stranger": "203.0.113.7", "next_to_net": "185.71.76.32", "loopback": "127.0.0.1", "nowhere": "", "address_with_port": "185.71.76.10:443"} {
		all = append(all, scenario{name: "webhook_forged_" + name, step: webhook(ip, paid)})
	}
	all = append(all, each("check", check, refusals[1:]...)...)
	all = append(all, each("invoice", invoice(order), refusals...)...)
	all = append(all, each("status", status(goldenPayment), refusals...)...)
	return append(all, each("refund", refund(goldenPayment, 19900, succeeded), refusals...)...)
}
