package provider

import (
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"
	"github.com/Miroshka000/mikan/sdk/addon-go/api"
	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"
)

// The codes of an Error the panel knows (points.yaml, payment.provider: errors). A provider's own
// refusal is <id>_<its code>, such as yookassa_refund_canceled.
const (
	CodeBadCredentials      = "bad_credentials"
	CodeBadRequest          = "bad_request"
	CodeNotFound            = "not_found"
	CodeProviderUnavailable = "provider_unavailable"
	// CodeBadSettings is of Check alone: the provider takes the keys, and a field does not fit it.
	CodeBadSettings = "bad_settings"
	// The library gives these itself.
	CodeMisconfigured = "adapter_misconfigured"
	CodeInternal      = "internal_error"
)

// Error is what the panel makes of a failure. Without Retry it is a refusal: the payment keeps the code,
// and a notification gets 403. With it the method does not answer now: a notification gets 503, and the
// provider sends it again.
type Error struct {
	Code  string
	Retry bool
	// Field and Text are of Check: the field of the form or the secret the admin sees the refusal at, and
	// what he reads there.
	Field string
	Text  manifest.Text

	reason error // for the journal, and for the admin when there is no Text
}

func (e *Error) Error() string {
	if e.reason == nil { // an Error an adapter wrote out itself
		return e.Code
	}
	return e.Code + ": " + e.reason.Error()
}

func (e *Error) Unwrap() error { return e.reason }

// At is e with the place in the form and the text of the admin. Without a text he reads that of the
// code, or the reason.
func (e *Error) At(field string, text manifest.Text) *Error {
	at := *e
	at.Field, at.Text = field, text
	return &at
}

func refusal(code, reason string) *Error { return &Error{Code: code, reason: errors.New(reason)} }

// BadCredentials: the provider refused the keys.
func BadCredentials(reason string) *Error { return refusal(CodeBadCredentials, reason) }

// BadSettings: the provider takes the keys, and the field of the form does not fit it.
func BadSettings(field, reason string) *Error {
	return refusal(CodeBadSettings, reason).At(field, nil)
}

// BadRequest: what was asked is not of its form, or a notification is forged.
func BadRequest(reason string) *Error { return refusal(CodeBadRequest, reason) }

// NotFound: the provider has no such invoice.
func NotFound(reason string) *Error { return refusal(CodeNotFound, reason) }

// Refused: the provider refused for a reason of its own; code is <id>_<its code>.
func Refused(code, reason string) *Error { return refusal(code, reason) }

// ProviderUnavailable: the provider did not answer, or answered nonsense.
func ProviderUnavailable(reason string) *Error {
	return &Error{Code: CodeProviderUnavailable, Retry: true, reason: errors.New(reason)}
}

// failureOf is err of an adapter for the panel. Any that is no *Error, one of the KV store among them,
// may be over later: a refusal would lose a paid purchase, a repeat loses nothing.
func failureOf(err error) *Error {
	var known *Error
	if errors.As(err, &known) {
		return known
	}
	return &Error{Code: CodeProviderUnavailable, Retry: true, reason: err}
}

// mistakes are the refusals of the panel an adapter gets for what it asked, and gets again however often
// it asks.
var mistakes = []addonauth.Code{addonauth.CodeEgressDenied, addonauth.CodeSecretHostDenied, addonauth.CodeSecretUnknown,
	addonauth.CodeSecretRefOnly, addonauth.CodeInjectInvalid, addonauth.CodeBodyTooLarge}

// ofPanel is err of net/fetch or of a check of a signature: a mistake of the adapter, or a provider that
// was not reached. A secret nobody has entered is the latter, for the admin may enter it.
func ofPanel(err error) *Error {
	var refused *api.Error
	if !errors.As(err, &refused) ||
		refused.Status != http.StatusUnprocessableEntity && !slices.Contains(mistakes, addonauth.Code(refused.Code)) {
		return failureOf(err)
	}
	return &Error{Code: CodeMisconfigured, reason: fmt.Errorf("%w%s", err, places(refused))}
}

// places are what a refusal points at. The values are left out: they may repeat the request.
func places(refused *api.Error) string {
	var b strings.Builder
	for _, d := range refused.Errors {
		b.WriteString("; " + d.Location + " " + d.Message)
	}
	return b.String()
}
