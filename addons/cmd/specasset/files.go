package main

import (
	"bytes"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
)

// localAsset reads an asset from a file, once it is the one src pins.
func localAsset(path string, src source) ([]byte, error) {
	if err := src.valid(); err != nil {
		return nil, err
	}
	asset, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return asset, src.pins(asset)
}

// writeFiles puts the files into the directory and SOURCE after them: a run cut short leaves the
// old SOURCE, which -check finds out.
func writeFiles(dir string, files map[string][]byte, src source) error {
	for _, name := range slices.Sorted(maps.Keys(files)) {
		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(path, files[name], 0o644); err != nil {
			return err
		}
	}
	return os.WriteFile(filepath.Join(dir, sourceFile), []byte(src.text()), 0o644)
}

// compareFiles refuses a directory whose JSON files are not exactly those of the asset.
func compareFiles(dir string, files map[string][]byte) error {
	for _, name := range slices.Sorted(maps.Keys(files)) {
		have, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(name)))
		if err != nil {
			return err
		}
		if !bytes.Equal(have, files[name]) {
			return fmt.Errorf("%s differs from the asset: a rule changes in mikan, then specasset writes it here", name)
		}
	}
	return fs.WalkDir(os.DirFS(dir), ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if _, ok := files[name]; !ok && filepath.Ext(name) == ".json" {
			return fmt.Errorf("%s is no file of the asset", name)
		}
		return nil
	})
}
