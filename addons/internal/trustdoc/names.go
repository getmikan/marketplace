package trustdoc

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// The files of a release. They lie side by side, as the assets of a GitHub release do.
const (
	RootFile      = "index.v3.json"
	TimestampFile = "timestamp.v3.json"
	// SigSuffix names the signature next to its file.
	SigSuffix = ".sig"
	// RotateFile is a publisher's rotation as mikan-addon rotate writes it, with its SigSuffix.
	RotateFile = "mikan.publisher.rotate.json"
	// ManifestFile is an addon's manifest in the repository of its author, and its template here.
	ManifestFile = "mikan.addon.json"
)

// MaxFiles bounds a release: GitHub takes 1000 assets, and a release refused with the last of them
// half uploaded is worse than one that is not signed.
const MaxFiles = 900

// setName is a name this package gives a file of a release.
var setName = regexp.MustCompile(`^(index\.v3|timestamp\.v3|manifest\.[0-9a-f]{64})\.json(\.sig)?$|` +
	`^(addon\.[a-z0-9][a-z0-9-]{1,38}\.[a-z][a-z0-9-]{1,31}|publisher\.[a-z0-9][a-z0-9-]{1,38})\.json$`)

// AddonFile is the doc of the addon ref.
func AddonFile(ref string) string {
	ns, name := splitRef(ref)
	return "addon." + ns + "." + name + ".json"
}

// PublisherFile is the doc of the publisher ns.
func PublisherFile(ns string) string { return "publisher." + ns + ".json" }

// VersionFile is the manifest with the hex sha256.
func VersionFile(sha256 string) string { return "manifest." + sha256 + ".json" }

func splitRef(ref string) (ns, name string) {
	ns, name, _ = strings.Cut(ref, "/")
	return ns, name
}

// Namespace is the ns of a ref.
func Namespace(ref string) string {
	ns, _ := splitRef(ref)
	return ns
}

// SHA256 is the hex sha256 of b.
func SHA256(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// Files are files of a release by name.
type Files map[string][]byte

// ReadFiles reads the files of a release of v3 in dir. What else lies there, such as the catalog
// of protocol v2, is not looked at.
func ReadFiles(dir string) (Files, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	files := Files{}
	for _, e := range entries {
		if !setName.MatchString(e.Name()) {
			continue
		}
		if len(files) == MaxFiles {
			return nil, fmt.Errorf("%s: over %d files of a release", dir, MaxFiles)
		}
		body, err := ReadFile(filepath.Join(dir, e.Name()), docMax)
		if err != nil {
			return nil, err
		}
		files[e.Name()] = body
	}
	return files, nil
}

// ReadFile reads a file of at most limit bytes.
func ReadFile(path string, limit int) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, int64(limit)+1))
	if err != nil {
		return nil, err
	}
	if len(b) > limit {
		return nil, fmt.Errorf("%s: over %d bytes", path, limit)
	}
	return b, nil
}

// Write puts the files into dir, which is made if need be.
func (f Files) Write(dir string) error {
	if err := f.checkCount(); err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	for name, body := range f {
		if err := os.WriteFile(filepath.Join(dir, name), body, 0o644); err != nil {
			return err
		}
	}
	return nil
}

func (f Files) checkCount() error {
	if len(f) > MaxFiles {
		return fmt.Errorf("the release has %d files, over %d: GitHub takes 1000", len(f), MaxFiles)
	}
	return nil
}

// Signed is the file name with the signature next to it.
func (f Files) Signed(name string) (Signed, error) {
	body, ok := f[name]
	if !ok {
		return Signed{}, fmt.Errorf("%s is missing", name)
	}
	sig, ok := f[name+SigSuffix]
	if !ok {
		return Signed{}, fmt.Errorf("%s is missing", name+SigSuffix)
	}
	return Signed{Body: body, Sig: sig}, nil
}

func (f Files) put(name string, s Signed) {
	f[name] = s.Body
	f[name+SigSuffix] = s.Sig
}
