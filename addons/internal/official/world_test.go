package official

import (
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"

	"github.com/getmikan/marketplace/addons/internal/trustdoc"
)

const testCommit = "0123456789abcdef0123456789abcdef01234567"

// edited is text with each old value, which must stand in it, changed to the new one.
func edited(t *testing.T, text string, oldNew ...string) string {
	t.Helper()
	for i := 0; i < len(oldNew); i += 2 {
		if !strings.Contains(text, oldNew[i]) {
			t.Fatalf("the fixture has no %s", oldNew[i])
		}
		text = strings.ReplaceAll(text, oldNew[i], oldNew[i+1])
	}
	return text
}

// filled is the manifest a build makes of the template.
func filled(t *testing.T, template string) *manifest.Manifest {
	t.Helper()
	_, m, err := trustdoc.Fill([]byte(template), trustdoc.Build{
		Digest: "sha256:" + strings.Repeat("1", 64), Commit: testCommit, Key: trustdoc.CatalogKey})
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func readText(t *testing.T, file string) string {
	t.Helper()
	body, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}

// refused wants one of the reasons to begin with want.
func refused(t *testing.T, name string, reasons []string, want string) {
	t.Helper()
	if !slices.ContainsFunc(reasons, func(r string) bool { return strings.HasPrefix(r, want) }) {
		t.Errorf("%s: %q, want %q", name, reasons, want)
	}
}
