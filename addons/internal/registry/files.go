package registry

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/Miroshka000/mikan/sdk/addon-go/addontrust"

	"github.com/getmikan/marketplace/addons/internal/github"
	"github.com/getmikan/marketplace/addons/internal/trustdoc"
)

// The files of the registry, by their path from the root of its repository.
const (
	treeDir       = "v3"
	publishersDir = treeDir + "/publishers/"
	addonsDir     = treeDir + "/addons/"
	manifestsDir  = treeDir + "/manifests/"
	revokedPath   = treeDir + "/revoked.json"
	keepFile      = ".gitkeep"
	extension     = ".json"
)

const (
	listingFormat = 3
	fileMax       = 256 << 10 // of any file: the largest is the one with the revocations
	filesMax      = 10_000
)

var formManifestPath = regexp.MustCompile(`^` + manifestsDir + `([0-9a-f]{64})\.json(\.sig)?$`)

func publisherPath(ns string) string { return publishersDir + ns + extension }
func listingPath(ref string) string  { return addonsDir + ref + extension }
func manifestPath(sha string) string { return manifestsDir + sha + extension }

// Listing is v3/addons/<ns>/<name>.json. Its publisher is in a file of his own, and what is revoked of
// it in v3/revoked.json: the doc of a release has all three.
type Listing struct {
	Format   int                `json:"format" strict:"required"`
	Ref      string             `json:"ref" strict:"required"`
	Repo     string             `json:"repo" strict:"required"`
	RepoID   int64              `json:"repo_id" strict:"required"`
	OwnerID  int64              `json:"owner_id" strict:"required"`
	Versions []trustdoc.Version `json:"versions" strict:"required"` // newest first
}

func (l Listing) version(v string) (trustdoc.Version, bool) {
	i := slices.IndexFunc(l.Versions, func(have trustdoc.Version) bool { return have.Version == v })
	if i < 0 {
		return trustdoc.Version{}, false
	}
	return l.Versions[i], true
}

func (l Listing) newest() trustdoc.Version { return trustdoc.Addon{Versions: l.Versions}.Newest() }

// Tree is what the registry has, by its files. It never changes: with gives another one.
type Tree struct {
	files      map[string][]byte // by path
	publishers map[string]trustdoc.Publisher
	listings   map[string]Listing
	revoked    trustdoc.Revoked
}

// Load reads the checkout of the registry in dir. That the files hold together, says Check.
func Load(dir string) (*Tree, error) {
	files := map[string][]byte{}
	err := filepath.WalkDir(filepath.Join(dir, treeDir), func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, err := filepath.Rel(dir, name)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if !d.Type().IsRegular() {
			return fmt.Errorf("%s is no regular file", rel)
		}
		if len(files) == filesMax {
			return fmt.Errorf("%s has over %d files", treeDir, filesMax)
		}
		files[rel], err = trustdoc.ReadFile(name, fileMax)
		return err
	})
	if err != nil {
		return nil, err
	}
	return parse(files)
}

// parse reads the files of the registry, each of which must be where its content puts it.
func parse(files map[string][]byte) (*Tree, error) {
	t := &Tree{files: files, publishers: map[string]trustdoc.Publisher{}, listings: map[string]Listing{}}
	body, ok := files[revokedPath]
	if !ok {
		return nil, errors.New(revokedPath + " is missing: without it nothing would stay revoked")
	}
	var err error
	if t.revoked, err = trustdoc.ReadRevoked(revokedPath, body); err != nil {
		return nil, err
	}
	for _, name := range slices.Sorted(maps.Keys(files)) {
		if name == revokedPath || path.Base(name) == keepFile {
			continue
		}
		if err := t.add(name, files[name]); err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
	}
	return t, nil
}

func (t *Tree) add(name string, body []byte) error {
	switch {
	case strings.HasPrefix(name, publishersDir):
		var p trustdoc.Publisher
		if err := addontrust.DecodeStrict(body, fileMax, &p); err != nil {
			return err
		}
		t.publishers[p.NS] = p
		return at(name, publisherPath(p.NS))
	case strings.HasPrefix(name, addonsDir):
		var l Listing
		if err := addontrust.DecodeStrict(body, fileMax, &l); err != nil {
			return err
		}
		if l.Format != listingFormat || len(l.Versions) == 0 {
			return fmt.Errorf("want the format %d and at least one version", listingFormat)
		}
		t.listings[l.Ref] = l
		return at(name, listingPath(l.Ref))
	}
	m := formManifestPath.FindStringSubmatch(name)
	switch {
	case m == nil:
		return errors.New("no such file belongs to the registry")
	case m[2] == "" && trustdoc.SHA256(body) != m[1]:
		return errors.New("its sha256 is not the one in its name")
	}
	return nil
}

func at(name, want string) error {
	if name != want {
		return fmt.Errorf("it belongs at %s", want)
	}
	return nil
}

// signed is the manifest of a version, by its sha256.
func (t *Tree) signed(sha string) (trustdoc.Signed, error) {
	name := manifestPath(sha)
	body, ok := t.files[name]
	sig, sigOK := t.files[name+trustdoc.SigSuffix]
	if !ok || !sigOK {
		return trustdoc.Signed{}, fmt.Errorf("%s or its %s is missing", name, trustdoc.SigSuffix)
	}
	return trustdoc.Signed{Body: body, Sig: sig}, nil
}

// Repos are the names of the repositories the registry has addons of, by their id on GitHub.
func (t *Tree) Repos() map[int64]string {
	repos := map[int64]string{}
	for _, l := range t.listings {
		repos[l.RepoID] = l.Repo
	}
	return repos
}

// with is the tree after the change.
func (t *Tree) with(change github.Change) (*Tree, error) {
	files := maps.Clone(t.files)
	for name, body := range change {
		if body == nil {
			delete(files, name)
		} else {
			files[name] = body
		}
	}
	return parse(files)
}

// encode is a file of the registry: the same content gives the same bytes on every run.
func encode(doc any) ([]byte, error) {
	b, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(b, '\n'), nil
}
