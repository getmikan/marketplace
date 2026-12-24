package contract

import (
	"io/fs"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/getmikan/marketplace/addons/spec"
)

// TestLoad: every rule of the files of the build is understood, the review of each scope among
// them, and one that is not stops the load.
func TestLoad(t *testing.T) {
	r, err := Load(spec.Files)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.scopes) == 0 || len(r.contributions) == 0 || len(r.selfWritable) == 0 {
		t.Errorf("%d scopes, %d contributions, %q", len(r.scopes), len(r.contributions), r.selfWritable)
	}
	for name, c := range map[string]struct{ file, old, new, want string }{
		"a new review":              {"scopes.json", `"registry": "manual"`, `"registry": "council"`, `the review "council"`},
		"a scope without a review":  {"scopes.json", `"review": {`, `"reviewed": {`, `the review ""`},
		"a new condition":           {"scopes.json", `"manual_if": {`, `"manual_unless": {`, "manual_unless"},
		"a new danger":              {"scopes.json", `"base": "crit"`, `"base": "fatal"`, `the danger "fatal"`},
		"a new tier":                {"scopes.json", `"verified"`, `"partner"`, `the tier "partner"`},
		"a limit without a maximum": {"scopes.json", `"max": 3650`, `"max": null`, "days_per_day has no maximum"},
		"a limit of no budget":      {"budgets.json", `"days_per_day"`, `"days_per_week"`, "days_per_day is no budget"},
		"a new way of K2":           {"scopes.json", `"treat_objects_as": "all"`, `"treat_objects_as": "own"`, "K2 widens"},
		"no K2":                     {"scopes.json", `"treat_objects_as"`, `"treat_as"`, "no combo"},
		"a point of a new tier":     {"points.json", `"community"`, `"partner"`, `the tier "partner"`},
		"a path of two points":      {"points.json", `"contributes": "routes"`, `"contributes": "jobs"`, "of two points"},
		"a new format":              {"points.json", `"format": 1`, `"format": 2`, "the format 2"},
	} {
		if _, err := Load(changed(t, c.file, c.old, c.new)); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %q", name, err, c.want)
		}
	}
}

// changed are the files of the build with one text of one of them replaced.
func changed(t *testing.T, file, before, after string) fs.FS {
	t.Helper()
	files := fstest.MapFS{}
	for _, name := range []string{"budgets.json", "scopes.json", "points.json"} {
		body, err := spec.Files.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		files[name] = &fstest.MapFile{Data: body}
	}
	body := string(files[file].Data)
	if !strings.Contains(body, before) {
		t.Fatalf("%s has no %s", file, before)
	}
	files[file].Data = []byte(strings.ReplaceAll(body, before, after))
	return files
}
