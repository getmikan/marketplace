package main

import (
	"errors"
	"fmt"
	"io/fs"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/Miroshka000/mikan/sdk/addon-go/addontrust"
	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"

	"github.com/getmikan/marketplace/addons/internal/official"
	"github.com/getmikan/marketplace/addons/internal/trustdoc"
	"github.com/getmikan/marketplace/addons/spec"
)

// The files of addons/ the catalog goes by besides its addons.
const (
	revokedFile       = "revoked.v3.json"
	timestampKeysFile = "timestamp-keys.v3.json"
	floorFile         = "root-floor.v3.json"
	sourceFile        = "source.json"
)

// The repositories addons are built from: this one, and mikan for what source.json names a commit of.
const (
	marketplaceRepo = "github.com/getmikan/marketplace"
	mikanRepo       = official.BotRepo
)

const smallFileMax = 64 << 10

// The directories addons lie in. The adapters share a Dockerfile and the code of
// internal/provider; a tool has its own Dockerfile and nothing of its image from around it.
const (
	paymentsDir = "payments"
	toolsDir    = "tools"
)

// imagePrefix is where the images are published. They are the packages of protocol v2: a new one
// of ghcr.io is private until somebody opens it by hand.
var imagePrefix = map[string]string{
	paymentsDir: "ghcr.io/getmikan/adapter-", toolsDir: "ghcr.io/getmikan/tool-",
}

// tree is what the repository says of the catalog.
type tree struct {
	addons    []addon  // by ref, without those revoked whole
	withdrawn []string // the refs of those, as long as they have a directory
	freshness []string
	revoked   trustdoc.Revoked
	floor     floor
	// rotation is a change of the publisher's key, nil without one.
	rotation *trustdoc.Signed
}

// addon is an addon by its directory.
type addon struct {
	id, dir      string // dir is under addons/, with slashes
	ref, version string
	image        string
	template     []byte
	// commit is what source.json names: the addon is built from another repository. "" for one
	// that is built from this.
	commit string
	auto   *trustdoc.AutoInstall
}

func readTree(root string) (tree, error) {
	var t tree
	var err error
	if t.revoked, err = readRevoked(root); err != nil {
		return t, err
	}
	if t.floor, err = readFloor(filepath.Join(root, floorFile)); err != nil {
		return t, err
	}
	if t.freshness, err = readTimestampKeys(root); err != nil {
		return t, err
	}
	if t.rotation, err = readRotation(root); err != nil {
		return t, err
	}
	addons, err := readAddons(root)
	for _, a := range addons {
		if t.revoked.Revokes(a.ref) {
			t.withdrawn = append(t.withdrawn, a.ref)
		} else {
			t.addons = append(t.addons, a)
		}
	}
	return t, err
}

func readRevoked(root string) (trustdoc.Revoked, error) {
	body, err := trustdoc.ReadFile(filepath.Join(root, revokedFile), 4*smallFileMax)
	if err != nil {
		return trustdoc.Revoked{}, err
	}
	return trustdoc.ReadRevoked(revokedFile, body)
}

// readTimestampKeys reads the keys of the freshness. The list is empty until the first of them is
// made, and no root is signed with such a list (tree.checkReady).
func readTimestampKeys(root string) ([]string, error) {
	var file struct {
		Keys []string `json:"timestamp_keys" strict:"required"`
	}
	if err := readJSON(filepath.Join(root, timestampKeysFile), &file); err != nil {
		return nil, err
	}
	if len(file.Keys) == 0 {
		return nil, nil
	}
	if err := trustdoc.CheckTimestampKeys(file.Keys); err != nil {
		return nil, fmt.Errorf("%s: %w", timestampKeysFile, err)
	}
	return file.Keys, nil
}

// readRotation reads the rotation of the publisher's key that mikan-addon rotate has written into
// the directory, nil when there is none.
func readRotation(root string) (*trustdoc.Signed, error) {
	body, err := trustdoc.ReadFile(filepath.Join(root, trustdoc.RotateFile), smallFileMax)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	sig, err := trustdoc.ReadFile(filepath.Join(root, trustdoc.RotateFile+trustdoc.SigSuffix), smallFileMax)
	if err != nil {
		return nil, err
	}
	return &trustdoc.Signed{Body: body, Sig: sig}, nil
}

func readJSON(file string, v any) error {
	body, err := trustdoc.ReadFile(file, smallFileMax)
	if err != nil {
		return err
	}
	if err := addontrust.DecodeStrict(body, smallFileMax, v); err != nil {
		return fmt.Errorf("%s: %w", filepath.Base(file), err)
	}
	return nil
}

// readAddons reads the addons of both directories. A directory without a manifest is no addon yet.
func readAddons(root string) ([]addon, error) {
	var addons []addon
	for _, category := range []string{paymentsDir, toolsDir} {
		files, err := filepath.Glob(filepath.Join(root, category, "*", trustdoc.ManifestFile))
		if err != nil {
			return nil, err
		}
		for _, file := range files {
			a, err := readAddon(root, category, filepath.Base(filepath.Dir(file)))
			if err != nil {
				return nil, fmt.Errorf("%s: %w", filepath.ToSlash(file), err)
			}
			if i := slices.IndexFunc(addons, func(b addon) bool { return b.ref == a.ref }); i >= 0 {
				return nil, fmt.Errorf("%s: %s is %s already", filepath.ToSlash(file), a.ref, addons[i].dir)
			}
			addons = append(addons, a)
		}
	}
	slices.SortFunc(addons, func(a, b addon) int { return strings.Compare(a.ref, b.ref) })
	return addons, nil
}

func readAddon(root, category, id string) (addon, error) {
	a := addon{id: id, dir: path.Join(category, id), ref: trustdoc.OfficialNS + "/" + id, image: imagePrefix[category] + id}
	dir := filepath.Join(root, category, id)
	var err error
	if a.template, err = trustdoc.ReadFile(filepath.Join(dir, trustdoc.ManifestFile), manifest.MaxBytes); err != nil {
		return a, err
	}
	src, err := readSource(dir)
	if err != nil {
		return a, err
	}
	a.commit = src.Commit
	m, err := a.trial()
	if err != nil {
		return a, err
	}
	a.version = m.Version
	switch {
	case m.Ref != a.ref:
		return a, fmt.Errorf("ref is %s, the directory says %s", m.Ref, a.ref)
	case m.Runtime.Type != manifest.RuntimeContainer || m.Runtime.Image != a.image:
		return a, fmt.Errorf("runtime is not a container of the image %s", a.image)
	case m.Source.Repo != src.Repo:
		return a, fmt.Errorf("source.repo is %s, it is built from %s", m.Source.Repo, src.Repo)
	case src.Version != "" && src.Version != m.Version:
		return a, fmt.Errorf("%s is of version %s, the manifest of %s", sourceFile, src.Version, m.Version)
	}
	a.auto, err = autoInstall(a)
	return a, err
}

// source is source.json: the commit of another repository an addon is built from.
type source struct {
	Repo    string `json:"repo" strict:"required"`
	Commit  string `json:"commit" strict:"required"`
	Version string `json:"version" strict:"required"`
}

// readSource reads source.json; an addon without one is built from this repository.
func readSource(dir string) (source, error) {
	var src source
	switch err := readJSON(filepath.Join(dir, sourceFile), &src); {
	case errors.Is(err, fs.ErrNotExist):
		return source{Repo: marketplaceRepo}, nil
	case err != nil:
		return src, err
	case src.Repo != mikanRepo:
		return src, fmt.Errorf("%s: repo is %s, want %s", sourceFile, src.Repo, mikanRepo)
	case !isCommit(src.Commit) || src.Version == "":
		return src, fmt.Errorf("%s: want the 40 hex digits of a commit, and a version", sourceFile)
	}
	return src, nil
}

func isCommit(s string) bool {
	return len(s) == 40 && strings.Trim(s, "0123456789abcdef") == "" && s != trustdoc.ZeroCommit
}

// trial is the manifest with some values in place of the zeros: a template no build could make a
// manifest of is refused before an image is built.
func (a addon) trial() (*manifest.Manifest, error) {
	b := trustdoc.Build{Digest: "sha256:" + strings.Repeat("1", 64), Commit: strings.Repeat("1", 40), Key: trustdoc.CatalogKey}
	if a.commit != "" {
		b.Commit = a.commit
	}
	_, m, err := trustdoc.Fill(a.template, b)
	return m, err
}

// autoInstall is the grant the contract gives an official addon without the admin, nil for one it
// has no ceiling of.
func autoInstall(a addon) (*trustdoc.AutoInstall, error) {
	official, err := spec.Files.ReadFile("official/" + a.id + ".json")
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return trustdoc.AutoInstallOf(a.ref, official)
}

// checkReady refuses to sign a root while the repository has no key of its freshness: a server
// takes no root without one. That key is online, so it must be none of those a reviewer guards.
func (t tree) checkReady(guarded ...string) error {
	if len(t.freshness) == 0 {
		return fmt.Errorf("%s names no key yet: put the public half of %s there, as catalog fingerprint prints it", timestampKeysFile, timestampSecret)
	}
	for _, key := range t.freshness {
		if slices.Contains(guarded, key) {
			return fmt.Errorf("%s: %s signs the catalog or its addons: the freshness needs a key of its own", timestampKeysFile, fingerprint(key))
		}
	}
	return nil
}
