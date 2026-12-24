package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"slices"
	"strings"
)

// taken are the files the marketplace reads, by their paths in addons/spec, and where the asset
// has them: a YAML file of the contract as its JSON copy, since Go's library reads no YAML.
var taken = map[string]string{
	"scopes.json":            "json/scopes.json",
	"points.json":            "json/points.json",
	"budgets.json":           "json/budgets.json",
	"features.json":          "json/features.json",
	"inbox.json":             "json/inbox.json",
	"official/telegram.json": "json/official/telegram.json",
	"manifest.schema.json":   "manifest.schema.json",
}

const (
	// fileMax bounds a file of the asset, unpackedMax all of them with the headers.
	fileMax     = 4 << 20
	unpackedMax = 64 << 20
)

// unpack reads the taken files of an asset by their paths in addons/spec. An asset is regular
// files under clean paths, each once; anything else in it refuses the whole of it.
func unpack(asset []byte) (map[string][]byte, error) {
	zr, err := gzip.NewReader(bytes.NewReader(asset))
	if err != nil {
		return nil, fmt.Errorf("the asset: %w", err)
	}
	// One byte over the bound, so that running out of it is told from the end of the archive.
	unpacked := &io.LimitedReader{R: zr, N: unpackedMax + 1}
	held, err := entries(tar.NewReader(unpacked))
	if unpacked.N <= 0 {
		return nil, fmt.Errorf("the asset unpacks to more than %d bytes", unpackedMax)
	}
	if err != nil {
		return nil, fmt.Errorf("the asset: %w", err)
	}
	files := make(map[string][]byte, len(taken))
	for name, path := range taken {
		body, ok := held[path]
		if !ok {
			return nil, fmt.Errorf("the asset has no %s", path)
		}
		files[name] = body
	}
	return files, nil
}

// entries checks every entry of the archive and reads those of the taken files.
func entries(archive *tar.Reader) (map[string][]byte, error) {
	wanted := slices.Collect(maps.Values(taken))
	seen, held := map[string]bool{}, map[string][]byte{}
	for {
		h, err := archive.Next()
		if errors.Is(err, io.EOF) {
			return held, nil
		}
		if err != nil {
			return nil, err
		}
		if err := checkEntry(h); err != nil {
			return nil, err
		}
		if seen[h.Name] {
			return nil, fmt.Errorf("%s is there twice", h.Name)
		}
		seen[h.Name] = true
		if !slices.Contains(wanted, h.Name) {
			continue
		}
		body, err := io.ReadAll(archive)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", h.Name, err)
		}
		held[h.Name] = body
	}
}

// checkEntry refuses what no file of the contract is: a link, a directory, a path that is not
// clean or leads out of the directory, and a size the bound of the archive does not see, as that
// of a sparse file.
func checkEntry(h *tar.Header) error {
	switch {
	case h.Typeflag != tar.TypeReg:
		return fmt.Errorf("%q is no regular file", h.Name)
	case !fs.ValidPath(h.Name) || strings.ContainsAny(h.Name, `\:`):
		return fmt.Errorf("the path %q", h.Name)
	case h.Size > fileMax:
		return fmt.Errorf("%s is larger than %d bytes", h.Name, fileMax)
	}
	return nil
}
