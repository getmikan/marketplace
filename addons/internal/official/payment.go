package official

import (
	"bytes"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"reflect"
	"slices"
	"strings"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"
	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"

	"github.com/getmikan/marketplace/addons/internal/contract"
)

// samples are the manifests of the adapters as mikan has agreed to them, and what those of protocol 1
// said of themselves. samples/SOURCE says where they are from.
//
//go:embed samples/*.json samples/v1/*.json
var samples embed.FS

// firstMajor is the major the installations of protocol 1 go over to, with what the admin entered
// then and nothing more.
const firstMajor = "3"

const paymentPoint = "payment"

// Adapter is a payment adapter as the catalog is about to have it.
type Adapter struct {
	ID       string
	Template []byte
	// Manifest is the one a build makes of the template, Previous that of the last version in the
	// catalog, nil for none.
	Manifest, Previous *manifest.Manifest
}

// Check holds the adapter to its rules and gives every reason to refuse it.
func (a Adapter) Check() []string {
	var reasons []string
	for _, p := range contract.Check(a.Manifest, addonauth.TierOfficial) {
		reasons = append(reasons, p.String())
	}
	reasons = append(reasons, onlyPays(a.Manifest)...)
	v1, err := readV1(a.ID)
	if err != nil {
		reasons = append(reasons, err.Error())
	}
	return slices.Concat(reasons, keepsSettings(a.Manifest, v1), a.newDemands(v1), a.asSample())
}

// onlyPays refuses all but the point of payments, a form, secrets the adapter only names, and the
// hosts of the provider. The store of an addon needs no word in the manifest.
func onlyPays(m *manifest.Manifest) []string {
	reasons := beyondPoints(m, []string{paymentPoint})
	for _, p := range m.Permissions {
		reasons = append(reasons, "it asks for "+permissionText(p))
	}
	pay := m.Contributes.Payment
	if pay == nil {
		return append(reasons, "it is no payment provider")
	}
	if len(pay.APIHosts) == 0 {
		reasons = append(reasons, "no api_hosts")
	}
	if len(pay.CheckoutHosts) == 0 {
		reasons = append(reasons, "no checkout_hosts")
	}
	for _, name := range slices.Sorted(maps.Keys(m.Secrets)) {
		for _, reason := range leaks(m.Secrets[name], pay.APIHosts) {
			reasons = append(reasons, "the secret "+name+": "+reason)
		}
	}
	return reasons
}

// leaks is where a key of the provider gets besides the API of the provider.
func leaks(s manifest.Secret, api []string) []string {
	var reasons []string
	if s.Delivery != manifest.DeliveryRef {
		reasons = append(reasons, "the adapter gets its value")
	}
	if s.OAuth2 != nil {
		reasons = append(reasons, "it comes by a login at another site")
	}
	for _, host := range s.Hosts {
		switch {
		case host.Setting != "":
			reasons = append(reasons, "goes to the host of the setting "+host.Setting)
		case !slices.Contains(api, host.Const):
			reasons = append(reasons, "goes to "+host.Const+", which is not in api_hosts")
		}
	}
	return reasons
}

// v1Setting is a setting of an adapter of protocol 1.
type v1Setting struct {
	Key      string `json:"key"`
	Type     string `json:"type"`
	Secret   bool   `json:"secret"`
	Required bool   `json:"required"`
}

// v1Types are the types of protocol 1 as those of a form of v3.
var v1Types = map[string]string{"string": "string", "bool": "boolean"}

// readV1 reads the settings the adapter had on protocol 1, nil for one that was never on it.
func readV1(id string) ([]v1Setting, error) {
	body, err := samples.ReadFile("samples/v1/" + id + ".json")
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var info struct {
		Settings []v1Setting `json:"settings"`
	}
	if err := json.Unmarshal(body, &info); err != nil {
		return nil, fmt.Errorf("the settings of v1: %w", err)
	}
	return info.Settings, nil
}

// keepsSettings wants every setting of v1 under its name: the panel takes over what the admin has
// entered by the names, and what finds no place is lost with the key of the provider in it.
func keepsSettings(m *manifest.Manifest, v1 []v1Setting) []string {
	var reasons []string
	for _, s := range v1 {
		if s.Secret {
			if _, ok := m.Secrets[s.Key]; !ok {
				reasons = append(reasons, "v1 has the secret "+s.Key+", the manifest does not")
			}
			continue
		}
		var field *manifest.Field
		if m.Settings != nil {
			field = m.Settings.Properties[s.Key]
		}
		switch {
		case field == nil:
			reasons = append(reasons, "v1 has the setting "+s.Key+", the manifest does not")
		case field.Type != v1Types[s.Type]:
			reasons = append(reasons, fmt.Sprintf("the setting %s is %s, and v1 has a %s", s.Key, field.Type, s.Type))
		}
	}
	return reasons
}

// newDemands refuses a field or a secret the admin must fill in after a mere update: until he does,
// nobody can pay. Such a thing comes with a new major.
func (a Adapter) newDemands(v1 []v1Setting) []string {
	var reasons []string
	refuse := func(had []string, did string) {
		for _, d := range demands(a.Manifest) {
			if !slices.Contains(had, d) {
				reasons = append(reasons, d+" is required, and "+did+" did without it: that needs a new major")
			}
		}
	}
	if len(v1) > 0 && major(a.Manifest.Version) == firstMajor {
		refuse(v1Demands(v1), "protocol 1")
	}
	if a.Previous != nil && major(a.Previous.Version) == major(a.Manifest.Version) {
		refuse(demands(a.Previous), a.Previous.Version)
	}
	return reasons
}

// demands is what the admin has to fill in. A secret has no word for being optional.
func demands(m *manifest.Manifest) []string {
	var list []string
	for _, name := range slices.Sorted(maps.Keys(m.Secrets)) {
		list = append(list, secretDemand(name))
	}
	if m.Settings != nil {
		for _, name := range m.Settings.Required {
			list = append(list, settingDemand(name))
		}
	}
	return list
}

func v1Demands(v1 []v1Setting) []string {
	var list []string
	for _, s := range v1 {
		switch {
		case s.Required && s.Secret:
			list = append(list, secretDemand(s.Key))
		case s.Required:
			list = append(list, settingDemand(s.Key))
		}
	}
	return list
}

func secretDemand(name string) string  { return "the secret " + name }
func settingDemand(name string) string { return "the setting " + name }

func major(version string) string {
	first, _, _ := strings.Cut(version, ".")
	return first
}

// asSample holds the template to the sample of the adapter in all but its texts and what every
// version has of its own. It goes by the files and not by their Manifest, which knows only the
// fields of this SDK.
func (a Adapter) asSample() []string {
	body, err := samples.ReadFile("samples/" + a.ID + ".json")
	if errors.Is(err, fs.ErrNotExist) {
		return []string{fmt.Sprintf("no sample of it: put its manifest into internal/official/samples/%s.json", a.ID)}
	}
	if err != nil {
		return []string{err.Error()}
	}
	want, err := form(body)
	if err != nil {
		return []string{"the sample: " + err.Error()}
	}
	got, err := form(a.Template)
	if err != nil {
		return []string{err.Error()}
	}
	var reasons []string
	for _, at := range differences("", got, want) {
		reasons = append(reasons, at+" is not as in the sample internal/official/samples/"+a.ID+".json")
	}
	return reasons
}

// form is a manifest without its texts, its version and what a build fills in.
func form(body []byte) (map[string]any, error) {
	d := json.NewDecoder(bytes.NewReader(body))
	d.UseNumber()
	var m map[string]any
	if err := d.Decode(&m); err != nil {
		return nil, err
	}
	for _, at := range [][]string{{"name"}, {"description"}, {"version"}, {"source", "commit"}, {"publisher", "key"},
		{"runtime", "digest"}, {"contributes", paymentPoint, "help"}} {
		drop(m, at...)
	}
	for _, secret := range object(m["secrets"]) {
		dropTitles(secret)
	}
	dropFieldTexts(m["settings"])
	return m, nil
}

// object is v as an object, nil when it is none.
func object(v any) map[string]any {
	o, _ := v.(map[string]any)
	return o
}

func drop(m map[string]any, path ...string) {
	for _, key := range path[:len(path)-1] {
		m = object(m[key])
	}
	delete(m, path[len(path)-1])
}

func dropTitles(v any) {
	delete(object(v), "title")
	delete(object(v), "description")
}

// dropFieldTexts drops the texts of the fields of an object of the form. A field may have the name
// title itself.
func dropFieldTexts(of any) {
	for _, field := range object(object(of)["properties"]) {
		for ; field != nil; field = object(field)["items"] {
			dropTitles(field)
			dropFieldTexts(field)
		}
	}
}

// differences are the pointers at which two values differ, the deepest of objects.
func differences(at string, got, want any) []string {
	g, w := object(got), object(want)
	if g == nil || w == nil {
		if reflect.DeepEqual(got, want) {
			return nil
		}
		return []string{at}
	}
	keys := maps.Clone(g)
	maps.Copy(keys, w)
	var found []string
	for _, key := range slices.Sorted(maps.Keys(keys)) {
		under := at + "/" + key
		_, inGot := g[key]
		_, inWant := w[key]
		if inGot != inWant {
			found = append(found, under)
			continue
		}
		found = append(found, differences(under, g[key], w[key])...)
	}
	return found
}
