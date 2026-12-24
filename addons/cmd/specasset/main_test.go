package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/ed25519"
	"encoding/base64"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	testTag    = "addon-spec-3.0-rc.1"
	testCommit = "0123456789abcdef0123456789abcdef01234567"
)

// contract are the entries of an asset with everything the marketplace takes and a file it leaves.
func contract() []tar.Header {
	entries := []tar.Header{{Name: "scopes.yaml"}}
	for _, path := range taken {
		entries = append(entries, tar.Header{Name: path})
	}
	return entries
}

// pack makes an asset whose regular files hold their own path, or as many zeros as Size says.
func pack(t *testing.T, entries ...tar.Header) []byte {
	t.Helper()
	var packed bytes.Buffer
	zw := gzip.NewWriter(&packed)
	tw := tar.NewWriter(zw)
	for _, h := range entries {
		body := []byte(h.Name)
		if h.Size > 0 {
			body = make([]byte, h.Size)
		}
		h.Mode, h.Size = 0o644, int64(len(body))
		if h.Typeflag != 0 {
			body, h.Size = nil, 0
		}
		if err := tw.WriteHeader(&h); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(body); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return packed.Bytes()
}

// mikan stands in for the releases of mikan.
type mikan struct {
	publisher
	key   ed25519.PrivateKey
	files map[string][]byte
}

func newMikan(t *testing.T) *mikan {
	pub, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	m := &mikan{key: key, files: map[string][]byte{}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, ok := m.files[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Write(body)
	}))
	t.Cleanup(srv.Close)
	m.publisher = publisher{url: srv.URL + "/", keys: []ed25519.PublicKey{pub}}
	return m
}

// publish puts an asset under the tag, signed for the version.
func (m *mikan) publish(tag, version string, asset []byte) {
	sig := ed25519.Sign(m.key, append([]byte("mikan addon spec "+version+"\n"), asset...))
	path := "/" + tag + "/" + tag + ".tgz"
	m.files[path] = asset
	m.files[path+".sig"] = []byte(base64.StdEncoding.EncodeToString(sig) + "\n")
}

func (m *mikan) run(t *testing.T, args ...string) error {
	return run(t.Context(), args, m.publisher, io.Discard)
}

func noFiles(t *testing.T, dir string) {
	t.Helper()
	left, err := os.ReadDir(dir)
	if err != nil || len(left) != 0 {
		t.Errorf("a refused asset left %v (%v)", left, err)
	}
}

func TestTag(t *testing.T) {
	m, dir := newMikan(t), t.TempDir()
	m.publish(testTag, "3.0-rc.1", pack(t, contract()...))
	if err := m.run(t, "-tag", testTag, "-dir", dir); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(dir, "official", "telegram.json"))
	if err != nil || string(got) != "json/official/telegram.json" {
		t.Errorf("official/telegram.json: %q, %v", got, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "scopes.yaml")); err == nil {
		t.Error("a file the marketplace does not read is there")
	}
	if err := m.run(t, "-check", "-dir", dir); err != nil {
		t.Errorf("the files just written: %v", err)
	}

	m.publish(testTag, "3.0-rc.1", pack(t, append(contract(), tar.Header{Name: "more.yaml"})...))
	for _, args := range [][]string{{"-tag", testTag, "-dir", dir}, {"-check", "-dir", dir}} {
		if err := m.run(t, args...); err == nil || !strings.Contains(err.Error(), "sha256") {
			t.Errorf("%s with another asset under the tag: %v", args[0], err)
		}
	}
}

func TestTagRefuses(t *testing.T) {
	good := pack(t, contract()...)
	for name, c := range map[string]struct {
		publish func(m *mikan)
		want    string
	}{
		"another key": {func(m *mikan) {
			_, m.key, _ = ed25519.GenerateKey(nil)
			m.publish(testTag, "3.0-rc.1", good)
		}, "no release key"},
		"another version": {func(m *mikan) { m.publish(testTag, "3.0-rc.2", good) }, "no release key"},
		"no signature":    {func(m *mikan) { m.files["/"+testTag+"/"+testTag+".tgz"] = good }, "404"},
		"a long signature": {func(m *mikan) {
			m.publish(testTag, "3.0-rc.1", good)
			m.files["/"+testTag+"/"+testTag+".tgz.sig"] = make([]byte, sigMax+1)
		}, "more than"},
		"other bytes": {func(m *mikan) {
			m.publish(testTag, "3.0-rc.1", good)
			m.files["/"+testTag+"/"+testTag+".tgz"] = pack(t, append(contract(), tar.Header{Name: "more.yaml"})...)
		}, "no release key"},
	} {
		t.Run(name, func(t *testing.T) {
			m, dir := newMikan(t), t.TempDir()
			c.publish(m)
			if err := m.run(t, "-tag", testTag, "-dir", dir); err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("%v, want %q", err, c.want)
			}
			noFiles(t, dir)
		})
	}
	if err := newMikan(t).run(t, "-tag", "v0.5.4.0", "-dir", t.TempDir()); err == nil || !strings.Contains(err.Error(), "no tag of a spec asset") {
		t.Errorf("a tag of a release: %v", err)
	}
}

func TestUnpackRefuses(t *testing.T) {
	for name, c := range map[string]struct {
		asset []byte
		want  string
	}{
		"a path out":       {pack(t, append(contract(), tar.Header{Name: "../scopes.json"})...), "the path"},
		"an absolute path": {pack(t, append(contract(), tar.Header{Name: "/scopes.json"})...), "the path"},
		"a Windows path":   {pack(t, append(contract(), tar.Header{Name: `..\scopes.json`})...), "the path"},
		"a symbolic link":  {pack(t, append(contract(), tar.Header{Name: "a", Typeflag: tar.TypeSymlink, Linkname: "../b"})...), "no regular file"},
		"a hard link":      {pack(t, append(contract(), tar.Header{Name: "a", Typeflag: tar.TypeLink, Linkname: "scopes.yaml"})...), "no regular file"},
		"a directory":      {pack(t, append(contract(), tar.Header{Name: "a/", Typeflag: tar.TypeDir})...), "no regular file"},
		"a file twice":     {pack(t, append(contract(), tar.Header{Name: "scopes.yaml"})...), "twice"},
		"a file missing":   {pack(t, contract()[:len(taken)]...), "the asset has no"},
		"a large file":     {pack(t, append(contract(), tar.Header{Name: "a", Size: fileMax + 1})...), "larger than"},
		"a bomb":           {pack(t, large(unpackedMax/fileMax)...), "unpacks to more"},
		"no archive":       {[]byte("not gzip"), "the asset"},
		"cut short":        {pack(t, contract()...)[:40], "the asset"},
	} {
		t.Run(name, func(t *testing.T) {
			dir, file := t.TempDir(), filepath.Join(t.TempDir(), "asset.tgz")
			if err := os.WriteFile(file, c.asset, 0o600); err != nil {
				t.Fatal(err)
			}
			err := newMikan(t).run(t, "-asset", file, "-sha256", sumOf(c.asset), "-commit", testCommit, "-dir", dir)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("%v, want %q", err, c.want)
			}
			noFiles(t, dir)
		})
	}
}

// large are n files of the largest size.
func large(n int) []tar.Header {
	var entries []tar.Header
	for i := range n {
		entries = append(entries, tar.Header{Name: "file-" + string(rune('a'+i)), Size: fileMax})
	}
	return entries
}

func TestLocalAsset(t *testing.T) {
	m, dir, asset := newMikan(t), t.TempDir(), pack(t, contract()...)
	file := filepath.Join(t.TempDir(), "asset.tgz")
	if err := os.WriteFile(file, asset, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := m.run(t, "-asset", file, "-sha256", strings.Repeat("0", 64), "-commit", testCommit, "-dir", dir); err == nil || !strings.Contains(err.Error(), "sha256") {
		t.Errorf("another sha256: %v", err)
	}
	noFiles(t, dir)
	if err := m.run(t, "-asset", file, "-sha256", sumOf(asset), "-commit", testCommit, "-dir", dir); err != nil {
		t.Fatal(err)
	}
	if err := m.run(t, "-check", "-dir", dir); err == nil || !strings.Contains(err.Error(), "-asset") {
		t.Errorf("a check of a commit without its asset: %v", err)
	}
	checked := []string{"-check", "-asset", file, "-dir", dir}
	if err := m.run(t, checked...); err != nil {
		t.Errorf("a check with the asset: %v", err)
	}

	// A rule changed by hand, and a file put beside the others.
	points := filepath.Join(dir, "points.json")
	if err := os.WriteFile(points, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := m.run(t, checked...); err == nil || !strings.Contains(err.Error(), "points.json differs") {
		t.Errorf("a changed rule: %v", err)
	}
	if err := os.WriteFile(points, []byte("json/points.json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "official", "mine.json"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := m.run(t, checked...); err == nil || !strings.Contains(err.Error(), "official/mine.json is no file") {
		t.Errorf("a file of its own: %v", err)
	}
}

func TestSource(t *testing.T) {
	sum := strings.Repeat("a", 64)
	for text, want := range map[string]source{
		"# why\n\ntag " + testTag + "\r\nsha256 " + sum + "\r\n": {Tag: testTag, SHA256: sum},
		"commit " + testCommit + "\nsha256 " + sum:               {Commit: testCommit, SHA256: sum},
	} {
		if got, err := parseSource(text); err != nil || got != want {
			t.Errorf("%q: %+v, %v", text, got, err)
		}
	}
	for _, text := range []string{
		"", "sha256 " + sum, "tag " + testTag, "tag main\nsha256 " + sum, "commit 0c762939c\nsha256 " + sum,
		"tag " + testTag + "\ncommit " + testCommit + "\nsha256 " + sum,
		"tag " + testTag + "\ntag " + testTag + "\nsha256 " + sum, "branch dev\nsha256 " + sum,
	} {
		if got, err := parseSource(text); err == nil {
			t.Errorf("%q is taken as %+v", text, got)
		}
	}
}

func TestReleaseKeys(t *testing.T) {
	if got := releases(); len(got.keys) != len(releaseKeys) || !strings.HasPrefix(got.url, "https://") {
		t.Errorf("%+v", got)
	}
}

// TestOptions: a run is one of the modes, with all it needs and nothing of another.
func TestOptions(t *testing.T) {
	for _, args := range []string{
		"", "extra", "-tag T -asset F", "-tag T -commit C", "-asset F", "-asset F -sha256 S", "-check -tag T", "-check -asset F -sha256 S",
	} {
		if o, err := parseOptions(strings.Fields(args)); err == nil {
			t.Errorf("%q is taken as %+v", args, o)
		}
	}
}
