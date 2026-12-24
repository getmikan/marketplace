package trustdoc

import (
	"crypto/ed25519"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/Miroshka000/mikan/sdk/addon-go/addontrust"
	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"
)

// What a template of a manifest has where only the build knows the value. manifest.Parse takes the
// first two for values, and refuses the key: under a key of zeros anybody's signature can be made.
var (
	ZeroDigest = "sha256:" + strings.Repeat("0", 64)
	ZeroCommit = strings.Repeat("0", 40)
	ZeroKey    = "ed25519:MCowBQYDK2VwAyEA" + strings.Repeat("A", 43) + "="
)

// Build is what a build puts in place of the zeros: the digest of the image, the commit it was
// built from and the key of the publisher.
type Build struct{ Digest, Commit, Key string }

// Fill makes the manifest of a version from its template: runtime.digest, source.commit and
// publisher.key get their values, and every other byte stays. Each of the zeros must stand in the
// template exactly once, and none may be left.
func Fill(template []byte, b Build) ([]byte, *manifest.Manifest, error) {
	text := string(template)
	for _, field := range []struct{ name, zero, value string }{
		{"runtime.digest", ZeroDigest, b.Digest}, {"source.commit", ZeroCommit, b.Commit}, {"publisher.key", ZeroKey, b.Key},
	} {
		if field.value == field.zero {
			return nil, nil, fmt.Errorf("no value for %s: it is still zeros", field.name)
		}
		if n := strings.Count(text, strconv.Quote(field.zero)); n != 1 {
			return nil, nil, fmt.Errorf("the zeros of %s stand in the template %d times, want 1", field.name, n)
		}
		text = strings.Replace(text, strconv.Quote(field.zero), strconv.Quote(field.value), 1)
	}
	if strings.Contains(text, ZeroCommit) || strings.Contains(text, ZeroKey) {
		return nil, nil, errors.New("zeros are left in the manifest")
	}
	m, err := manifest.Parse([]byte(text))
	if err != nil {
		return nil, nil, err
	}
	if m.Source == nil || m.Publisher == nil || m.Runtime.Digest != b.Digest || m.Source.Commit != b.Commit || m.Publisher.Key != b.Key {
		return nil, nil, errors.New("the zeros of the template stand in other fields than runtime.digest, source.commit and publisher.key")
	}
	return []byte(text), m, nil
}

// SignManifest signs the bytes of a manifest as its publisher does.
func SignManifest(body []byte, key ed25519.PrivateKey) (Signed, error) {
	return sign(addontrust.ContextManifest, key, body)
}

// OpenManifest reads a manifest signed by the key it names itself. Whose key that is, says the
// publisher of the addon.
func OpenManifest(s Signed) (*manifest.Manifest, ed25519.PublicKey, error) {
	m, err := manifest.Parse(s.Body)
	if err != nil {
		return nil, nil, err
	}
	if m.Publisher == nil {
		return nil, nil, errors.New("the manifest names no publisher")
	}
	key, err := addontrust.ParsePublisherKey(m.Publisher.Key)
	if err != nil {
		return nil, nil, err
	}
	if _, err := s.verify(addontrust.ContextManifest, key); err != nil {
		return nil, nil, err
	}
	return m, key, nil
}

// NewVersion is the line of an addon's doc for a manifest its publisher signed.
func NewVersion(s Signed, m *manifest.Manifest, publishedAt string) Version {
	v := Version{Version: m.Version, ManifestSHA256: SHA256(s.Body), ManifestSig: strings.TrimRight(string(s.Sig), " \t\r\n"),
		Digest: digestOf(m), PublishedAt: publishedAt}
	if m.Source != nil {
		v.Source = &Source{Repo: m.Source.Repo, Commit: m.Source.Commit}
	}
	return v
}

// digestOf is the digest of what the host runs, the image or the module.
func digestOf(m *manifest.Manifest) string {
	if m.Runtime.Type == manifest.RuntimeWASM {
		return m.Runtime.Module
	}
	return m.Runtime.Digest
}
