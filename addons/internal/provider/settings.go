package provider

// Settings are the fields of the form that are no secrets, as the item brought them: in payment.check
// they are those the admin is about to save. The panel has checked them by the manifest.
type Settings map[string]any

// String is a field of the type string, "" without a value.
func (s Settings) String(name string) string {
	v, _ := s[name].(string)
	return v
}

// Bool is a field of the type boolean, false without a value.
func (s Settings) Bool(name string) bool {
	v, _ := s[name].(bool)
	return v
}
