package main

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// floor is root-floor.v3.json, the newest root a reviewer has approved, as the main branch knows
// it. The signature of a root does not say that it is not an old one: whoever may write releases
// could put last year's back, with all that was revoked since, and have the daily job sign its
// freshness. Such a token cannot write to main.
type floor struct {
	Seq    int64  `json:"seq" strict:"required"`
	SHA256 string `json:"sha256" strict:"required"`
}

var formSHA256 = regexp.MustCompile(`^[0-9a-f]{64}$`)

var errNoFloor = errors.New(floorFile + " names no root yet: put there the line catalog build printed for the root that is published")

func readFloor(file string) (floor, error) {
	var f floor
	if err := readJSON(file, &f); err != nil {
		return f, err
	}
	if f.empty() {
		return f, nil
	}
	if f.Seq < 1 || !formSHA256.MatchString(f.SHA256) {
		return f, fmt.Errorf("%s: want the seq of a root and the hex sha256 of its bytes", floorFile)
	}
	return f, nil
}

func (f floor) empty() bool { return f == floor{} }

// check refuses a root older than the floor, or another one under its seq. A newer one passes: the
// line in Git comes by a pull request after the release.
func (f floor) check(root floor) error {
	switch {
	case f.empty():
		return errNoFloor
	case root.Seq < f.Seq:
		return fmt.Errorf("the root has seq %d, below %d of %s: it is an old one put back", root.Seq, f.Seq, floorFile)
	case root.Seq == f.Seq && root != f:
		return fmt.Errorf("the root with seq %d is not the one of %s: sha256 %s", root.Seq, floorFile, root.SHA256)
	}
	return nil
}

// checkOwn is check for a root of this repository's own releases, before the first floor is in Git
// as well: there is one root alone then, for no second is planned without it.
func (f floor) checkOwn(root floor) error {
	if f.empty() && root.Seq == 1 {
		return nil
	}
	return f.check(root)
}

// parseApproved reads -approved, <seq>:<sha256> of the root the run has made.
func parseApproved(text string) (floor, error) {
	seq, sha256, _ := strings.Cut(text, ":")
	n, err := strconv.ParseInt(seq, 10, 64)
	if err != nil || n < 1 || !formSHA256.MatchString(sha256) {
		return floor{}, errors.New("-approved: want <seq>:<hex sha256> of a root")
	}
	return floor{Seq: n, SHA256: sha256}, nil
}
