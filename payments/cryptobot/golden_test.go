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
	goldenSecrets  = map[string]string{"token": cbToken}
	goldenIgnore   []string
)

func goldenProvider(m catalog.Manifest, hc *http.Client, _ *slog.Logger, _ func() time.Time) adapter.Provider {
	return &cryptoBot{api: "https://pay.crypt.bot/api", testAPI: "https://testnet-pay.crypt.bot/api", hc: hc, manifest: m}
}

func goldenRefusals() []answer {
	refuse := func(status int, code, name string) answer {
		return reply(status, `{"ok":false,"error":{"code":`+code+`,"name":"`+name+`"}}`)
	}
	return []answer{
		refuse(http.StatusBadRequest, "400", "AMOUNT_TOO_SMALL"),
		refuse(http.StatusUnauthorized, "401", "UNAUTHORIZED"),
		refuse(http.StatusForbidden, "403", "METHOD_DISABLED"),
		refuse(http.StatusNotFound, "404", "METHOD_NOT_FOUND"),
		refuse(http.StatusConflict, "409", "not a name"),
		refuse(http.StatusUnprocessableEntity, "422", ""),
		refuse(http.StatusTooManyRequests, "429", "TOO_MANY_REQUESTS"),
		refuse(http.StatusInternalServerError, "500", "INTERNAL"),
		reply(http.StatusBadGateway, `<html>Bad Gateway</html>`),
		reply(http.StatusOK, `<html>It works</html>`),
		unreachable(),
	}
}

const goldenBotURL = "https://t.me/CryptoBot?start=IV7"

func goldenInvoice(status, amount, more string) string {
	return `{"invoice_id":7,"hash":"IV7","currency_type":"fiat","status":"` + status + `","fiat":"RUB","amount":` + amount +
		`,"payload":"mikan-4217","bot_invoice_url":"` + goldenBotURL + `"` + more + `}`
}

func goldenItems(invoices ...string) answer {
	return reply(http.StatusOK, `{"ok":true,"result":{"items":[`+strings.Join(invoices, ",")+`]}}`)
}

func goldenScenarios() []scenario {
	all := append(goldenChecks(), goldenInvoices()...)
	all = append(all, goldenStatuses()...)
	return append(all, goldenWebhooks()...)
}

func goldenChecks() []scenario {
	check := func(answers ...answer) step { return step{op: "check", body: map[string]any{}, answers: answers} }
	me := reply(http.StatusOK, `{"ok":true,"result":{"app_id":1,"name":"mikan","payment_processing_bot_username":"CryptoBot"}}`)
	return append([]scenario{
		{name: "check", step: check(me)},
		{name: "check_testnet", settings: map[string]any{"testnet": true}, step: check(me)},
		{name: "check_mainnet", settings: map[string]any{"testnet": false}, step: check(me)},
		{name: "check_wrong_key", secrets: map[string]string{"token": "12345:AAanother-token-for-tests"},
			step: check(reply(http.StatusUnauthorized, `{"ok":false,"error":{"code":401,"name":"UNAUTHORIZED"}}`))},
		{name: "check_unauthorized_by_name", step: check(reply(http.StatusOK, `{"ok":false,"error":{"code":401,"name":"UNAUTHORIZED"}}`))},
		{name: "check_odd_result", step: check(reply(http.StatusOK, `{"ok":true,"result":[]}`))},
	}, each("check", check(), goldenRefusals()...)...)
}

func goldenInvoices() []scenario {
	order := map[string]any{"payment_id": 4217, "idempotency_key": "mikan-4217", "amount": 19900, "currency": "RUB", "description": "VPN · Месяц",
		"return_url": "https://panel.example.com/tg", "webhook_url": "https://panel.example.com/s9Hj/pay/addon/cryptobot/tok"}
	browser := with(order, "browser_checkout", true)
	const web = `,"web_app_invoice_url":"https://t.me/CryptoBot/app?startapp=invoice-IV7"`
	invoice := func(body map[string]any, answers ...answer) step {
		return step{op: "invoice", body: body, answers: answers}
	}
	made := func(more string) answer {
		return reply(http.StatusOK, `{"ok":true,"result":`+goldenInvoice("active", `"199.00"`, more)+`}`)
	}
	none := goldenItems()
	others := `{"invoice_id":6,"status":"active","fiat":"RUB","amount":"199.00","payload":"mikan-4216","bot_invoice_url":"https://t.me/CryptoBot?start=IV6"}`
	all := []scenario{
		{name: "invoice", step: invoice(order, none, made(web))},
		{name: "invoice_testnet", settings: map[string]any{"testnet": true}, step: invoice(order, none, made(""))},
		{name: "invoice_usd", step: invoice(with(order, "currency", "USD", "amount", 250), none, made(""))},
		{name: "invoice_no_description", step: invoice(with(order, "description", ""), none, made(""))},
		{name: "invoice_long_description", step: invoice(with(order, "description", strings.Repeat("Месяц <1&2> ", 100)), none, made(""))},
		{name: "invoice_no_return_url", step: invoice(with(order, "return_url", ""), none, made(""))},
		{name: "invoice_again", step: invoice(order, goldenItems(others, goldenInvoice("active", `"199.00"`, web)))},
		{name: "invoice_of_another_order", step: invoice(order, goldenItems(others), made(""))},
		{name: "invoice_browser", step: invoice(browser, none, made(web))},
		{name: "invoice_browser_again", step: invoice(browser, goldenItems(goldenInvoice("active", `"199.00"`, web)))},
		{name: "invoice_browser_bot_link", step: invoice(browser, none, made(""))},
		{name: "invoice_other_currency", step: invoice(with(order, "currency", "GBP"))},
		{name: "invoice_no_amount", step: invoice(with(order, "amount", 0))},
		{name: "invoice_no_link", step: invoice(order, none, reply(http.StatusOK, `{"ok":true,"result":{"invoice_id":7,"status":"active"}}`))},
	}
	all = append(all, each("invoice_lookup", invoice(order), goldenRefusals()...)...)
	return append(all, each("invoice", invoice(order, none), goldenRefusals()...)...)
}

func goldenStatuses() []scenario {
	status := func(id string, answers ...answer) step {
		return step{op: "status", body: map[string]any{"external_id": id}, answers: answers}
	}
	return append([]scenario{
		{name: "status_active", step: status("7", goldenItems(goldenInvoice("active", `"199.00"`, "")))},
		{name: "status_paid", step: status("7", goldenItems(goldenInvoice("paid", `"199.00"`, "")))},
		{name: "status_expired", step: status("7", goldenItems(goldenInvoice("expired", `"199.00"`, "")))},
		{name: "status_unknown_word", step: status("7", goldenItems(goldenInvoice("new_word", `"199.00"`, "")))},
		{name: "status_testnet", settings: map[string]any{"testnet": true}, step: status("7", goldenItems(goldenInvoice("paid", `"199.00"`, "")))},
		{name: "status_amount_number", step: status("7", goldenItems(goldenInvoice("paid", `199`, "")))},
		{name: "status_amount_one_decimal", step: status("7", goldenItems(goldenInvoice("paid", `"199.5"`, "")))},
		{name: "status_fraction_of_kopeck", step: status("7", goldenItems(goldenInvoice("paid", `"199.999"`, "")))},
		{name: "status_in_crypto", step: status("7", goldenItems(`{"invoice_id":7,"currency_type":"crypto","asset":"TON","amount":"1.5","status":"paid"}`))},
		{name: "status_no_invoice", step: status("999", goldenItems())},
		{name: "status_another_invoice", step: status("999", goldenItems(goldenInvoice("paid", `"199.00"`, "")))},
		{name: "status_bad_id", step: status("1,2")},
		{name: "status_no_id", step: status("")},
	}, each("status", status("7"), goldenRefusals()...)...)
}

func goldenWebhooks() []scenario {
	webhook := func(body string, headers map[string][]string) step {
		return step{op: "webhook", body: notification("203.0.113.7", body, headers)}
	}
	signed := func(token, body string) map[string][]string {
		return map[string][]string{"Content-Type": {"application/json"}, "Crypto-Pay-Api-Signature": {sign(token, []byte(body))}}
	}
	genuine := func(body string) step { return webhook(body, signed(cbToken, body)) }
	paid := `{"update_id":1,"update_type":"invoice_paid","request_date":"2026-12-24T10:00:00.000Z","payload":` + goldenInvoice("paid", `"199.00"`, "") + `}`
	return []scenario{
		{name: "webhook_paid", step: genuine(paid)},
		{name: "webhook_uppercase_signature", step: webhook(paid, map[string][]string{"Crypto-Pay-Api-Signature": {strings.ToUpper(sign(cbToken, []byte(paid)))}})},
		{name: "webhook_other_update", step: genuine(`{"update_id":2,"update_type":"invoice_expired","payload":{"invoice_id":8}}`)},
		{name: "webhook_no_invoice", step: genuine(`{"update_id":3,"update_type":"invoice_paid","payload":{}}`)},
		{name: "webhook_not_an_update", step: genuine(`[1,2]`)},
		{name: "webhook_empty", step: genuine(``)},
		{name: "webhook_forged_no_signature", step: webhook(paid, map[string][]string{})},
		{name: "webhook_forged_token", step: webhook(paid, signed("999:AAother", paid))},
		{name: "webhook_forged_not_hex", step: webhook(paid, map[string][]string{"Crypto-Pay-Api-Signature": {"zz"}})},
		{name: "webhook_forged_body", step: webhook(paid, signed(cbToken, paid+" "))},
		{name: "webhook_forged_half_signature", step: webhook(paid, map[string][]string{"Crypto-Pay-Api-Signature": {sign(cbToken, []byte(paid))[:32]}})},
	}
}
