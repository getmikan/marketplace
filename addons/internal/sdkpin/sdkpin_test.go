package sdkpin

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

const sdk = "github.com/Miroshka000/mikan/sdk/addon-go"

// TestOneDependency: the SDK, at a commit or a tag of mikan, and nothing beside it. A replace
// would build here and nowhere else, the images among them.
func TestOneDependency(t *testing.T) {
	data, err := os.ReadFile("../../go.mod")
	if err != nil {
		t.Fatal(err)
	}
	mod := string(data)
	if !regexp.MustCompile(`(?m)^go 1\.27\.5$`).MatchString(mod) {
		t.Error("go.mod: want go 1.27.5, the version mikan is built with")
	}
	if regexp.MustCompile(`(?m)^\s*(replace|toolchain)\b`).MatchString(mod) {
		t.Error("go.mod: replace and toolchain are not for this module")
	}
	required := regexp.MustCompile(`(?m)^(?:require)?\s*([a-z0-9.-]+\.[a-z]+/\S+) (v\S+)`).FindAllStringSubmatch(mod, -1)
	if len(required) != 1 || required[0][1] != sdk {
		t.Fatalf("go.mod: want %s alone, have %q", sdk, required)
	}
	if v := required[0][2]; strings.HasPrefix(v, "v0.0.0-0001") {
		t.Errorf("go.mod: %s stands for no commit", v)
	}
}
