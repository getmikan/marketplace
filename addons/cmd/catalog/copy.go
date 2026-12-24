package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"path/filepath"
)

// copy hands the catalog of the last release on to one in which nothing of v3 changes, and prints
// the line of its root as build does. Of addons/ it reads the floor alone: whatever is wrong there,
// the catalog of protocol v2 has to come out.
func (c command) copy(args []string) error {
	fs := flag.NewFlagSet("copy", flag.ContinueOnError)
	root, key := rootFlag(fs), keyFlag(fs)
	previous := fs.String("previous", "", "the directory with the files of the last release")
	out := fs.String("out", "dist", "the directory of the release")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *previous == "" {
		return errors.New("-previous is required")
	}
	f, err := readFloor(filepath.Join(*root, floorFile))
	if err != nil {
		return err
	}
	last, err := c.lastSet(f, *previous, *key)
	if err != nil {
		return err
	}
	if last == nil {
		return fmt.Errorf("%s has no catalog of v3 to copy", *previous)
	}
	made := floor{Seq: last.Root.Seq, SHA256: last.RootSHA256}
	// Until the first floor is in Git there is one root alone: no second is planned without it.
	if !f.empty() || made.Seq != 1 {
		if err := f.check(made.Seq, made.SHA256); err != nil {
			return fmt.Errorf("the last release: %w", err)
		}
	}
	if err := last.Files().Write(*out); err != nil {
		return err
	}
	return json.NewEncoder(c.out).Encode(made)
}
