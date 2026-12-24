package trustdoc

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/getmikan/marketplace/addons/spec"
)

const testTemplate = `{
  "manifest": 3, "ref": "getmikan/yookassa", "version": "3.0.0",
  "name": {"en": "YooKassa"}, "description": {"en": "Cards"},
  "source": {"repo": "github.com/getmikan/marketplace", "commit": "0000000000000000000000000000000000000000"},
  "publisher": {"ns": "getmikan", "key": "ed25519:MCowBQYDK2VwAyEAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="},
  "engines": {"addon-api": ">=3.0 <4"},
  "runtime": {"type": "container", "image": "ghcr.io/getmikan/adapter-yookassa",
    "digest": "sha256:0000000000000000000000000000000000000000000000000000000000000000"}
}
`

func testBuild() Build {
	return Build{Digest: "sha256:" + strings.Repeat("a", 64), Commit: strings.Repeat("b", 40), Key: textOf(testKey("getmikan"))}
}

// TestFill: a manifest is its template with three values in the place of zeros, and no zeros are
// left in it.
func TestFill(t *testing.T) {
	b := testBuild()
	body, m, err := Fill([]byte(testTemplate), b)
	if err != nil {
		t.Fatal(err)
	}
	if m.Runtime.Digest != b.Digest || m.Source.Commit != b.Commit || m.Publisher.Key != b.Key {
		t.Errorf("%+v %+v %+v", m.Runtime, m.Source, m.Publisher)
	}
	back := strings.NewReplacer(b.Digest, ZeroDigest, b.Commit, ZeroCommit, b.Key, ZeroKey).Replace(string(body))
	if back != testTemplate {
		t.Errorf("other bytes of the template have changed:\n%s", back)
	}
	replaced := func(old, with string) []byte { return []byte(strings.Replace(testTemplate, old, with, 1)) }
	for name, bad := range map[string]struct {
		template []byte
		build    Build
	}{
		"a digest in the template":   {replaced(ZeroDigest, b.Digest), b},
		"zeros of a commit twice":    {replaced(`"3.0.0",`, `"3.0.0", "homepage": "`+ZeroCommit+`",`), b},
		"zeros inside another text":  {replaced(`"Cards"`, `"Cards `+ZeroCommit+`"`), b},
		"zeros in the wrong field":   {replaced(`"Cards"`, `"`+ZeroCommit+`"`), b},
		"a build without a digest":   {[]byte(testTemplate), Build{Digest: ZeroDigest, Commit: b.Commit, Key: b.Key}},
		"a build without a key":      {[]byte(testTemplate), Build{Digest: b.Digest, Commit: b.Commit, Key: ZeroKey}},
		"what is no digest":          {[]byte(testTemplate), Build{Digest: `sha256:"`, Commit: b.Commit, Key: b.Key}},
		"a manifest no server takes": {replaced(`"manifest": 3`, `"manifest": 4`), b},
	} {
		if _, _, err := Fill(bad.template, bad.build); err == nil {
			t.Errorf("%s: filled", name)
		}
	}
	// The commit moved into the description: each stands once, and in the wrong place.
	swapped := strings.NewReplacer(`"`+ZeroCommit+`"`, `"`+strings.Repeat("c", 40)+`"`, `"Cards"`, `"`+ZeroCommit+`"`).Replace(testTemplate)
	if _, _, err := Fill([]byte(swapped), b); err == nil {
		t.Error("the commit went into the description")
	}
}

// TestTrim: an addon keeps its newest versions and the one min_safe_version sends servers to.
func TestTrim(t *testing.T) {
	versions := func(list ...string) (v []Version) {
		for _, version := range list {
			v = append(v, Version{Version: version})
		}
		return v
	}
	for _, c := range []struct {
		minSafe    string
		have, want []Version
	}{
		{"", versions("3.0.9", "3.0.10", "3.0.8"), versions("3.0.10", "3.0.9")},
		{"3.0.8", versions("3.0.8", "3.0.9", "3.0.10"), versions("3.0.10", "3.0.8")},
		{"3.0.9", versions("3.0.9", "3.1.0-rc.1"), versions("3.1.0-rc.1", "3.0.9")},
	} {
		a := Addon{Versions: c.have, MinSafe: c.minSafe}
		a.Trim(2)
		if !reflect.DeepEqual(a.Versions, c.want) {
			t.Errorf("min_safe %q: %v, want %v", c.minSafe, a.Versions, c.want)
		}
	}
}

func TestCompareVersions(t *testing.T) {
	ordered := []string{"3.0.0-rc.2", "3.0.0-rc.10", "3.0.0", "3.0.2", "3.0.10", "3.1.0", "10.0.0"}
	for i, a := range ordered {
		for j, b := range ordered {
			if got := CompareVersions(a, b); (got < 0) != (i < j) || (got == 0) != (i == j) {
				t.Errorf("CompareVersions(%s, %s) = %d", a, b, got)
			}
		}
	}
	if CompareVersions("3.0.0+a", "3.0.0+b") != 0 {
		t.Error("the build after + counts")
	}
}

// TestAutoInstall: the grant of the bot is the ceiling of the contract, and it reads back the same.
func TestAutoInstall(t *testing.T) {
	official, err := spec.Files.ReadFile("official/telegram.json")
	if err != nil {
		t.Fatal(err)
	}
	auto, err := AutoInstallOf("getmikan/telegram", official)
	if err != nil {
		t.Fatal(err)
	}
	body, err := json.Marshal(auto)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"bot:holder"`, `{"fields":["pii"],"objects":"subject","scope":"users:read"}`} {
		if !strings.Contains(string(body), want) {
			t.Errorf("no %s in %s", want, body)
		}
	}
	var again AutoInstall
	if err := decode("auto_install", body, docMax, &again); err != nil || !reflect.DeepEqual(*auto, again) {
		t.Errorf("reads back as %+v, %v", again, err)
	}
	if _, err := AutoInstallOf("getmikan/yookassa", official); err == nil {
		t.Error("the bot's ceiling was taken for another addon's")
	}
	if _, err := AutoInstallOf("getmikan/telegram", []byte(`{"addon": {"ref": "getmikan/telegram"}, "ceiling": []}`)); err == nil {
		t.Error("an empty ceiling was taken")
	}
}

// TestFilesLimit: a release GitHub would not take whole is refused before it is written.
func TestFilesLimit(t *testing.T) {
	files := Files{}
	for i := range MaxFiles + 1 {
		files[VersionFile(SHA256([]byte{byte(i), byte(i >> 8)}))] = nil
	}
	if err := files.Write(t.TempDir()); err == nil {
		t.Errorf("%d files written", len(files))
	}
}
