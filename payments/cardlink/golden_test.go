package main

import (
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/getmikan/marketplace/internal/adapter"
	"github.com/getmikan/marketplace/internal/catalog"
)

const goldenToken = "72|golden-cardlink-token-for-tests"

var (
	goldenSettings = map[string]any{"shop_id": shopID}
	goldenSecrets  = map[string]string{"api_token": goldenToken}
	goldenIgnore   []string
)

func goldenProvider(m catalog.Manifest, hc *http.Client, log *slog.Logger, _ func() time.Time) adapter.Provider {
	return &cardlink{api: "https://cardlink.link/api/v1", hc: hc, manifest: m, log: log}
}

func goldenRefusal(status int, key string) answer {
	return reply(status, `{"success":false,"message":"api:error.`+key+`"}`)
}

// goldenRefusals are Cardlink's refusals but 422, which a bill with return URLs is tried again after.
func goldenRefusals() []answer {
	return []answer{
		reply(http.StatusBadRequest, `{"message":"Bad request"}`),
		reply(http.StatusUnauthorized, `{"message":"Unauthenticated."}`),
		reply(http.StatusForbidden, `<html>Forbidden</html>`),
		reply(http.StatusNotFound, `{"message":"Not found"}`),
		reply(http.StatusConflict, `{"success":"false","message":"Conflict"}`),
		reply(http.StatusTooManyRequests, `{"message":"Too Many Attempts."}`),
		reply(http.StatusInternalServerError, `{"message":"Server Error"}`),
		reply(http.StatusBadGateway, `<html>Bad Gateway</html>`),
		unreachable(),
	}
}

func goldenScenarios() []scenario {
	all := append(goldenChecks(), goldenInvoices()...)
	all = append(all, goldenStatuses()...)
	return append(all, goldenWebhooks()...)
}

func goldenChecks() []scenario {
	check := func(answers ...answer) step { return step{op: "check", body: map[string]any{}, answers: answers} }
	return append([]scenario{
		{name: "check", step: check(reply(http.StatusOK, `{"success":"true","balances":[{"currency":"RUB","balance_available":"93988.37000000"}]}`))},
		{name: "check_wrong_key", secrets: map[string]string{"api_token": "72|another-token-for-tests"},
			step: check(reply(http.StatusUnauthorized, `{"message":"Unauthenticated."}`))},
		{name: "check_ip_denied", step: check(goldenRefusal(http.StatusForbidden, "ip_access_denied"))},
		{name: "check_merchant_banned", step: check(goldenRefusal(http.StatusForbidden, "merchant.banned"))},
		{name: "check_refused", step: check(reply(http.StatusOK, `{"success":false,"message":"in words"}`))},
		{name: "check_http_422", step: check(reply(http.StatusUnprocessableEntity, `{"message":"in words"}`))},
	}, each("check", check(), goldenRefusals()...)...)
}

func goldenInvoices() []scenario {
	order := map[string]any{"payment_id": 4217, "idempotency_key": "mikan-4217", "amount": 19900, "currency": "RUB", "description": "VPN · Месяц",
		"return_url": "https://panel.example.com/tg", "webhook_url": "https://panel.example.com/s9Hj/pay/addon/cardlink/tok"}
	invoice := func(body map[string]any, answers ...answer) step {
		return step{op: "invoice", body: body, answers: answers}
	}
	shop := func(kv ...any) map[string]any { return with(goldenSettings, kv...) }
	opened := reply(http.StatusOK, `{"success":"true","link_url":"https://cardlink.link/link/`+billID+`","link_page_url":"https://cardlink.link/transfer/`+billID+`","bill_id":"`+billID+`"}`)
	invalid := reply(http.StatusUnprocessableEntity, `{"message":"The success url must match the shop's domain.","errors":{"success_url":["in words"]}}`)
	return append([]scenario{
		{name: "invoice", step: invoice(order, opened)},
		{name: "invoice_method", settings: shop("method", "SBP"), step: invoice(order, opened)},
		{name: "invoice_payer_pays_commission", settings: shop("method", "BANK_CARD", "payer_pays_commission", true), step: invoice(order, opened)},
		{name: "invoice_no_commission", settings: shop("payer_pays_commission", false), step: invoice(order, opened)},
		{name: "invoice_no_return_url", step: invoice(with(order, "return_url", ""), opened)},
		{name: "invoice_no_description", step: invoice(with(order, "description", "  "), opened)},
		{name: "invoice_long_description", step: invoice(with(order, "description", strings.Repeat("Месяц <1&2> ", 30)), opened)},
		{name: "invoice_usd", step: invoice(with(order, "currency", "USD", "amount", 250), opened)},
		{name: "invoice_eur", step: invoice(with(order, "currency", "EUR", "amount", 5), opened)},
		{name: "invoice_other_currency", step: invoice(with(order, "currency", "GBP"))},
		{name: "invoice_no_amount", step: invoice(with(order, "amount", 0))},
		{name: "invoice_wrong_shop", settings: shop("shop_id", "Other123"), step: invoice(order, goldenRefusal(http.StatusForbidden, "shop_not_found"))},
		{name: "invoice_foreign_shop", step: invoice(order, goldenRefusal(http.StatusForbidden, "access_denied"))},
		{name: "invoice_shop_on_another_domain", step: invoice(order, invalid, opened)},
		{name: "invoice_invalid_twice", step: invoice(order, invalid, invalid)},
		{name: "invoice_invalid_then_down", step: invoice(order, invalid, reply(http.StatusInternalServerError, `{"message":"Server Error"}`))},
		{name: "invoice_invalid_no_return_url", step: invoice(with(order, "return_url", ""), invalid)},
		{name: "invoice_second_link", step: invoice(order, reply(http.StatusOK, `{"success":"true","link_url":"https://cardlink.link/link/`+billID+`","bill_id":"`+billID+`"}`))},
		{name: "invoice_no_link", step: invoice(order, reply(http.StatusOK, `{"success":"true","bill_id":"`+billID+`"}`))},
		{name: "invoice_http_link", step: invoice(order, reply(http.StatusOK, `{"success":"true","link_page_url":"http://cardlink.link/transfer/`+billID+`","bill_id":"`+billID+`"}`))},
		{name: "invoice_not_json", step: invoice(order, reply(http.StatusOK, `<html>It works</html>`))},
	}, each("invoice", invoice(order), goldenRefusals()...)...)
}

func goldenStatuses() []scenario {
	bill := func(status, active, amount, currency string) answer {
		return reply(http.StatusOK, `{"id":"`+billID+`","order_id":"mikan-4217","status":"`+status+`","active":`+active+
			`,"type":"NORMAL","amount":`+amount+`,"currency_in":"`+currency+`","created_at":"2026-12-24 10:00:00","success":true}`)
	}
	status := func(id string, answers ...answer) step {
		return step{op: "status", body: map[string]any{"external_id": id}, answers: answers}
	}
	return append([]scenario{
		{name: "status_new", step: status(billID, bill("NEW", "true", "199", "RUB"))},
		{name: "status_process", step: status(billID, bill("PROCESS", "true", "199", "RUB"))},
		{name: "status_success", step: status(billID, bill("SUCCESS", "true", "199", "RUB"))},
		{name: "status_success_closed", step: status(billID, bill("SUCCESS", "false", "199", "RUB"))},
		{name: "status_overpaid", step: status(billID, bill("OVERPAID", "false", "199", "RUB"))},
		{name: "status_underpaid", step: status(billID, bill("UNDERPAID", "true", "199", "RUB"))},
		{name: "status_fail", step: status(billID, bill("FAIL", "true", "199", "RUB"))},
		{name: "status_fail_closed", step: status(billID, bill("FAIL", "false", "199", "RUB"))},
		{name: "status_new_closed", step: status(billID, bill("NEW", "false", "199", "RUB"))},
		{name: "status_active_unknown", step: status(billID, bill("NEW", "null", "199", "RUB"))},
		{name: "status_one_decimal", step: status(billID, bill("SUCCESS", "false", "199.5", "RUB"))},
		{name: "status_two_decimals", step: status(billID, bill("SUCCESS", "false", "100.05", "RUB"))},
		{name: "status_zero_decimals", step: status(billID, bill("SUCCESS", "false", `"199.00000000"`, "RUB"))},
		{name: "status_whole_string", step: status(billID, bill("SUCCESS", "false", `"35400"`, "RUB"))},
		{name: "status_fraction_of_kopeck", step: status(billID, bill("SUCCESS", "false", "177.451", "RUB"))},
		{name: "status_lowercase_currency", step: status(billID, bill("SUCCESS", "false", "2.50", "usd"))},
		{name: "status_no_currency", step: status(billID, bill("SUCCESS", "false", "199", ""))},
		{name: "status_unknown_bill", step: status("Unknown12", goldenRefusal(http.StatusForbidden, "bill_not_found"))},
		{name: "status_http_422", step: status(billID, reply(http.StatusUnprocessableEntity, `{"message":"in words"}`))},
		{name: "status_not_json", step: status(billID, reply(http.StatusOK, `<html>It works</html>`))},
		{name: "status_bad_id", step: status("../etc")},
		{name: "status_no_id", step: status("")},
	}, each("status", status(billID), goldenRefusals()...)...)
}

func goldenWebhooks() []scenario {
	webhook := func(body string) step {
		return step{op: "webhook", body: notification("203.0.113.5", body, map[string][]string{"Content-Type": {"application/x-www-form-urlencoded"}})}
	}
	sig := signature(goldenToken, "199.00", "mikan-4217")
	paid := func(status, sum, sig string) step { return webhook(postback(status, sum, "mikan-4217", billID, sig)) }
	all := []scenario{
		{name: "webhook_success", step: paid("SUCCESS", "199.00", sig)},
		{name: "webhook_overpaid", step: paid("OVERPAID", "199.00", sig)},
		{name: "webhook_lowercase_signature", step: paid("SUCCESS", "199.00", strings.ToLower(sig))},
		{name: "webhook_fail", step: paid("FAIL", "199.00", sig)},
		{name: "webhook_underpaid", step: paid("UNDERPAID", "199.00", sig)},
		{name: "webhook_no_status", step: paid("", "199.00", sig)},
		{name: "webhook_no_bill", step: webhook(postback("SUCCESS", "199.00", "mikan-4217", "", sig))},
		{name: "webhook_forged_token", step: paid("SUCCESS", "199.00", signature("guess", "199.00", "mikan-4217"))},
		{name: "webhook_forged_sum", step: paid("SUCCESS", "1.00", sig)},
		{name: "webhook_forged_no_signature", step: paid("SUCCESS", "199.00", "")},
		{name: "webhook_json", step: webhook(`{"Status":"SUCCESS"}`)},
		{name: "webhook_not_form", step: webhook("%zz")},
		{name: "webhook_empty", step: webhook("")},
	}
	for name, form := range map[string]url.Values{
		"p2p_deal": {"TrsId": {"AbxvAM6vJk"}, "InvId": {"p2p-1"}, "Status": {"SUCCESS"}, "Amount": {"123"}, "Currency": {"RUB"},
			"SignatureValue": {signature(goldenToken, "123", "AbxvAM6vJk")}},
		"payout": {"TrsId": {"ZqmawDQ9B7l"}, "Amount": {"50010.00000000"}, "IsAuto": {"false"}, "Status": {"SUCCESS"},
			"SignatureValue": {signature(goldenToken, "50010.00000000", "ZqmawDQ9B7l")}},
		"refund": {"Id": {"R1"}, "Amount": {"199.00"}, "Currency": {"RUB"}, "Status": {"SUCCESS"}, "InvId": {"mikan-4217"},
			"BillId": {billID}, "PaymentId": {"P1"}, "SignatureValue": {signature(goldenToken, "199.00", "RUB", billID, "P1", "R1")}},
		"chargeback": {"Id": {"C1"}, "Status": {"SUCCESS"}, "InvId": {"mikan-4217"}, "BillId": {billID}, "PaymentId": {"P1"},
			"SignatureValue": {signature(goldenToken, billID, "P1", "C1")}},
	} {
		all = append(all, scenario{name: "webhook_" + name, step: webhook(form.Encode())})
		form.Set("SignatureValue", signature("guess", "123", "AbxvAM6vJk"))
		all = append(all, scenario{name: "webhook_forged_" + name, step: webhook(form.Encode())})
	}
	return all
}
