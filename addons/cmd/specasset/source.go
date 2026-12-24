package main

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// sourceFile says in the directory which asset its files come from.
const sourceFile = "SOURCE"

// source is what SOURCE says: lines of a word and its value, and comments after #. An asset that
// mikan published has a tag, one made from a commit that commit.
type source struct {
	Tag, Commit, SHA256 string
}

var (
	commitName = regexp.MustCompile(`^[0-9a-f]{40}$`)
	sumText    = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

func (s source) valid() error {
	switch {
	case (s.Tag == "") == (s.Commit == ""):
		return errors.New("want a tag or a commit of mikan, one of them")
	case s.Tag != "" && !tagName.MatchString(s.Tag):
		return fmt.Errorf("the tag %q, want addon-spec-<version>", s.Tag)
	case s.Commit != "" && !commitName.MatchString(s.Commit):
		return fmt.Errorf("the commit %q, want all 40 digits of its name", s.Commit)
	case !sumText.MatchString(s.SHA256):
		return fmt.Errorf("the sha256 %q, want 64 hex digits", s.SHA256)
	}
	return nil
}

// name is the source for a message.
func (s source) name() string {
	if s.Tag != "" {
		return s.Tag
	}
	return "the commit " + s.Commit
}

// pins refuses an asset of another sha256.
func (s source) pins(asset []byte) error {
	if got := sumOf(asset); got != s.SHA256 {
		return fmt.Errorf("the asset has the sha256 %s, want %s of %s", got, s.SHA256, s.name())
	}
	return nil
}

func (s source) text() string {
	word, value := "tag", s.Tag
	if s.Tag == "" {
		word, value = "commit", s.Commit
	}
	return fmt.Sprintf("%s %s\nsha256 %s\n", word, value, s.SHA256)
}

func readSource(dir string) (source, error) {
	path := filepath.Join(dir, sourceFile)
	body, err := os.ReadFile(path)
	if err != nil {
		return source{}, err
	}
	s, err := parseSource(string(body))
	if err != nil {
		return source{}, fmt.Errorf("%s: %w", path, err)
	}
	return s, nil
}

func parseSource(text string) (source, error) {
	var s source
	fields := map[string]*string{"tag": &s.Tag, "commit": &s.Commit, "sha256": &s.SHA256}
	for line := range strings.Lines(text) {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		word, value, _ := strings.Cut(line, " ")
		field, ok := fields[word]
		if !ok || *field != "" {
			return source{}, fmt.Errorf("the line %q", line)
		}
		*field = value
	}
	return s, s.valid()
}

// sameTagSameAsset refuses another asset under the tag the files already come from: a published
// one does not change, so its release was made again.
func sameTagSameAsset(dir string, next source) error {
	had, err := readSource(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if had.Tag == next.Tag && had.SHA256 != next.SHA256 {
		return fmt.Errorf("%s had the sha256 %s and has %s now: a published asset does not change", next.Tag, had.SHA256, next.SHA256)
	}
	return nil
}

func sumOf(asset []byte) string {
	sum := sha256.Sum256(asset)
	return hex.EncodeToString(sum[:])
}
