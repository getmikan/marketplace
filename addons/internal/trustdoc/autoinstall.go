package trustdoc

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
)

// AutoInstall is what the panel gives the official bot without asking. Each scope is its name, or
// an object with the name, objects and fields.
type AutoInstall struct {
	Scopes []any `json:"scopes" strict:"required"`
}

// AutoInstallOf makes the auto_install of the official addon ref from its file in the contract,
// official/<name>.json: all its ceiling. No one writes it by hand.
func AutoInstallOf(ref string, official []byte) (*AutoInstall, error) {
	var file struct {
		Addon   struct{ Ref string }
		Ceiling []struct {
			Scope   string
			Objects []string
			Fields  []string
		}
	}
	if err := json.Unmarshal(official, &file); err != nil {
		return nil, fmt.Errorf("the ceiling of %s: %w", ref, err)
	}
	if file.Addon.Ref != ref {
		return nil, fmt.Errorf("the ceiling of %s: the file is of %q", ref, file.Addon.Ref)
	}
	auto := &AutoInstall{Scopes: []any{}}
	for _, c := range file.Ceiling {
		if len(c.Objects) > 1 {
			return nil, fmt.Errorf("the ceiling of %s: %s has several objects, and auto_install takes one", ref, c.Scope)
		}
		auto.Scopes = append(auto.Scopes, autoScope(c.Scope, c.Objects, c.Fields))
	}
	return auto, auto.check().of("the ceiling of " + ref)
}

// autoScope is a scope in the form a doc reads back in.
func autoScope(scope string, objects, fields []string) any {
	if len(objects) == 0 && len(fields) == 0 {
		return scope
	}
	s := map[string]any{"scope": scope}
	if len(objects) > 0 {
		s["objects"] = objects[0]
	}
	if len(fields) > 0 {
		list := make([]any, len(fields))
		for i, f := range fields {
			list[i] = f
		}
		s["fields"] = list
	}
	return s
}

// What a scope of auto_install may say besides its name.
var (
	autoObjects = []any{"subject", "contacts", "own", "segment", "all", "event"}
	autoFields  = []any{"pii", "credential"}
)

func (a *AutoInstall) check() *flaw {
	if a == nil {
		return nil
	}
	return firstFlaw(need(len(a.Scopes) >= 1, "/scopes", "want at least one scope"), checkEach("/scopes", a.Scopes, checkAutoScope))
}

func checkAutoScope(scope any) *flaw {
	object, ok := scope.(map[string]any)
	if !ok {
		return checkScope(scope)
	}
	for _, key := range slices.Sorted(maps.Keys(object)) {
		value := object[key]
		switch key {
		case "scope":
		case "objects":
			if !slices.Contains(autoObjects, value) {
				return &flaw{at: "/objects", reason: "unknown objects"}
			}
		case "fields":
			if f := checkAutoFields(value).under("/fields"); f != nil {
				return f
			}
		default:
			return &flaw{at: "/" + key, reason: "unknown field"}
		}
	}
	return checkScope(object["scope"]).under("/scope")
}

func checkScope(scope any) *flaw {
	text, ok := scope.(string)
	return need(ok && len(text) <= 64 && formScope.MatchString(text), "", "want a scope")
}

func checkAutoFields(value any) *flaw {
	list, _ := value.([]any)
	known := func(field any) *flaw { return need(slices.Contains(autoFields, field), "", "want pii or credential") }
	return firstFlaw(need(len(list) >= 1, "", "want a list of fields"), checkEach("", list, known),
		checkUnique("", list, func(field any) string { return fmt.Sprint(field) }))
}
