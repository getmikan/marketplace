package official

import (
	"slices"
	"strings"
	"testing"

	"github.com/getmikan/marketplace/addons/internal/trustdoc"
)

var adapters = []string{"cardlink", "cryptobot", "platega", "rollypay", "tribute", "yookassa"}

// adapterOf is an adapter whose template in the repository is template.
func adapterOf(t *testing.T, id, template string) Adapter {
	t.Helper()
	return Adapter{ID: id, Template: []byte(template), Manifest: filled(t, template)}
}

func templateOf(t *testing.T, id string) string {
	t.Helper()
	return readText(t, "../../payments/"+id+"/"+trustdoc.ManifestFile)
}

// TestAdapters: each has its sample and the settings of its v1, and holds to both.
func TestAdapters(t *testing.T) {
	for _, id := range adapters {
		a := adapterOf(t, id, templateOf(t, id))
		if reasons := a.Check(); reasons != nil {
			t.Errorf("%s: %q", id, reasons)
		}
		if v1, err := readV1(id); err != nil || len(v1) == 0 {
			t.Errorf("%s: the settings of v1: %+v, %v", id, v1, err)
		}
	}
	// A new version with other texts asks for the same.
	a := adapterOf(t, "yookassa", edited(t, templateOf(t, "yookassa"), `"version": "3.0.0"`, `"version": "3.0.1"`, "Bank cards and SBP", "Cards", "Shop ID", "Shop", "The shop ID and", "The ID and"))
	a.Previous = filled(t, templateOf(t, "yookassa"))
	if reasons := a.Check(); reasons != nil {
		t.Errorf("%q", reasons)
	}
}

func TestAdapterRefused(t *testing.T) {
	const shopID, vat = `"shop_id": {
        "type": "string"`, `"receipt_vat_code": {`
	template := templateOf(t, "yookassa")
	for name, c := range map[string]struct {
		change []string
		want   string
	}{
		"a permission":  {[]string{`"secrets"`, `"permissions": [{"scope": "service:read"}], "secrets"`}, "it asks for service:read"},
		"egress":        {[]string{`"secrets"`, `"egress": [{"host": "example.com"}], "secrets"`}, "egress to example.com:443"},
		"events":        {[]string{`"contributes": {`, `"contributes": {"events": {"subscribe": ["user.created"]},`}, "contributes events"},
		"a page":        {[]string{`"contributes": {`, `"contributes": {"ui": {"bundle": "sha256:` + strings.Repeat("2", 64) + `", "pages": [{"id": "main", "title": {"en": "P"}}]},`}, "contributes ui"},
		"a newer point": {[]string{`"contributes": {`, `"contributes": {"novel": {"optional": true},`}, "contributes novel"},
		"a host of the form": {[]string{shopID, `"shop_id": {"x-mikan-egress": true, "format": "host",
        "type": "string"`}, "/settings/properties/shop_id opens"},
		"a key in hand": {[]string{`"inject"`, `"delivery": "value", "inject"`}, "the secret secret_key: the adapter gets its value"},
		"a key to elsewhere": {[]string{`"hosts": [
        "api.yookassa.ru"`, `"hosts": [
        "example.com"`}, "the secret secret_key: goes to example.com"},
		"a setting is gone":   {[]string{`"receipt_vat_code"`, `"vat_code"`}, "v1 has the setting receipt_vat_code"},
		"another type":        {[]string{vat, `"receipt_vat_code": {"type": "integer", "title": {"en": "V"}}, "vat_code": {`}, "the setting receipt_vat_code is integer"},
		"a secret is renamed": {[]string{`"secret_key": {`, `"api_key": {`}, "v1 has the secret secret_key"},
		"a new required one":  {[]string{`"required": [`, `"required": ["receipt_vat_code",`}, "the setting receipt_vat_code is required"},
		"a new secret":        {[]string{`"secrets": {`, `"secrets": {"salt": {"title": {"en": "Salt"}},`}, "the secret salt is required"},
		"a new host":          {[]string{`"yoomoney.ru"`, `"yoomoney.ru", "example.com"`}, "/contributes/payment/checkout_hosts is not as in the sample"},
		"more memory":         {[]string{`"mem_mb": 64`, `"mem_mb": 128`}, "/runtime/mem_mb is not as in the sample"},
		"a field the sample does not have": {[]string{`"mem_mb": 64`, `"mem_mb": 64`, `"addon-api": ">=3.0 <4"`, `"addon-api": ">=3.0 <4", "features": ["x"]`},
			"/engines/features is not as in the sample"},
	} {
		refused(t, name, adapterOf(t, "yookassa", edited(t, template, c.change...)).Check(), c.want)
	}

	bare := adapterOf(t, "yookassa", template)
	bare.Manifest.Contributes.Payment.APIHosts, bare.Manifest.Contributes.Payment.CheckoutHosts = nil, nil
	refused(t, "no hosts of the API", bare.Check(), "no api_hosts")
	refused(t, "no hosts of the page", bare.Check(), "no checkout_hosts")
	bare.Manifest.Contributes.Payment = nil
	refused(t, "no payment", bare.Check(), "it is no payment provider")
	refused(t, "no sample", adapterOf(t, "acme", edited(t, template, "getmikan/yookassa", "getmikan/acme")).Check(), "no sample")
}

// TestAdapterMajor: what a version of the same major needs of the admin, its last version needed as
// well. The rule of v1 is over with 3.x.
func TestAdapterMajor(t *testing.T) {
	template := templateOf(t, "yookassa")
	more := edited(t, template, `"version": "3.0.0"`, `"version": "4.1.0"`, `"required": [`, `"required": ["receipt_vat_code",`)
	a := adapterOf(t, "yookassa", more)
	a.Previous = filled(t, edited(t, template, `"version": "3.0.0"`, `"version": "4.0.0"`))
	refused(t, "a minor", a.Check(), "the setting receipt_vat_code is required, and 4.0.0 did without it")
	a.Previous = filled(t, template)
	if reasons := a.newDemands(nil); reasons != nil {
		t.Errorf("a new major: %q", reasons)
	}
}

func TestChanges(t *testing.T) {
	template := templateOf(t, "yookassa")
	was := filled(t, template)
	if got := Changes(was, was); got != nil {
		t.Errorf("the same manifest: %q", got)
	}
	next := filled(t, edited(t, template, `"yoomoney.ru"`, `"pay.yoomoney.ru"`, `"secrets"`,
		`"permissions": [{"scope": "users:read", "objects": "subject", "fields": ["pii"], "limits": {"a": 5}}], "egress": [{"host": "example.com", "ports": [443, 8443]}], "secrets"`))
	want := []string{"+ permission users:read{subject, pii, a 5}", "+ egress example.com:443", "+ egress example.com:8443",
		"+ checkout_hosts pay.yoomoney.ru", "- checkout_hosts yoomoney.ru"}
	if got := Changes(was, next); !slices.Equal(got, want) {
		t.Errorf("%q, want %q", got, want)
	}
	if got := Changes(nil, was); !slices.Equal(got, []string{"+ api_hosts api.yookassa.ru", "+ checkout_hosts yoomoney.ru"}) {
		t.Errorf("a new addon: %q", got)
	}
}
