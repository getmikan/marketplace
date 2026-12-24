package registry

import (
	"errors"
	"fmt"

	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"

	"github.com/getmikan/marketplace/addons/internal/github"
	"github.com/getmikan/marketplace/addons/internal/trustdoc"
)

// ReleaseFiles are the files of an author's release the registry reads, each with the most bytes it
// may have, by mikan's trust.yaml.
var ReleaseFiles = map[string]int64{
	trustdoc.ManifestFile:                      64 << 10,
	trustdoc.ManifestFile + trustdoc.SigSuffix: 256,
	trustdoc.RotateFile:                        4 << 10,
	trustdoc.RotateFile + trustdoc.SigSuffix:   256,
}

// Source is the latest release of an author's repository: a manifest that holds by its own signature.
// Whether its key and its namespace are the author's says the Tree.
type Source struct {
	Repo     github.Repo
	Signed   trustdoc.Signed
	Manifest *manifest.Manifest
	// Key is the key that signed the manifest.
	Key string
	// Rotation is the change of the publisher's key the release has, nil for none. Nobody has
	// checked it yet.
	Rotation *trustdoc.Signed
	// PublishedAt is when the release came out, as the documents write a time.
	PublishedAt string
}

// ReadSource reads a release of repo, with those of its ReleaseFiles it has.
func ReadSource(repo github.Repo, rel *github.Release) (*Source, error) {
	signed, err := signedFile(rel, trustdoc.ManifestFile)
	if err != nil {
		return nil, err
	}
	if signed == nil {
		return nil, fmt.Errorf("the latest release has no %s", trustdoc.ManifestFile)
	}
	m, key, err := trustdoc.OpenManifest(*signed)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", trustdoc.ManifestFile, err)
	}
	rotation, err := signedFile(rel, trustdoc.RotateFile)
	if err != nil {
		return nil, err
	}
	if rel.PublishedAt.IsZero() {
		return nil, errors.New("GitHub does not say of the release when it came out")
	}
	return &Source{Repo: repo, Signed: *signed, Manifest: m, Key: trustdoc.KeyText(key), Rotation: rotation,
		PublishedAt: trustdoc.Time(rel.PublishedAt)}, nil
}

// signedFile is the file name of the release with its signature, nil when there is no such file.
func signedFile(rel *github.Release, name string) (*trustdoc.Signed, error) {
	body, ok := rel.Files[name]
	if !ok {
		return nil, nil
	}
	sig, ok := rel.Files[name+trustdoc.SigSuffix]
	if !ok {
		return nil, fmt.Errorf("%s is not signed: the release has no %s", name, name+trustdoc.SigSuffix)
	}
	return &trustdoc.Signed{Body: body, Sig: sig}, nil
}
