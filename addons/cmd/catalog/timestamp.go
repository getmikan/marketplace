package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"path/filepath"

	"github.com/getmikan/marketplace/addons/internal/trustdoc"
)

// freshness is what timestamp prints: for the job to warn of a root that ends soon and of a line of
// root-floor.v3.json that is behind.
type freshness struct {
	Seq         int64  `json:"seq"`
	Expires     string `json:"expires"`
	RootSeq     int64  `json:"root_seq"`
	RootSHA256  string `json:"root_sha256"`
	RootExpires string `json:"root_expires"`
	RootDays    int    `json:"root_days"`
	FloorBehind bool   `json:"floor_behind"`
}

func (c command) timestamp(args []string) error {
	fs := flag.NewFlagSet("timestamp", flag.ContinueOnError)
	key := keyFlag(fs)
	rootFile := fs.String("root", "", "the root, index.v3.json with its .sig next to it")
	floorPath := fs.String("floor", "", "root-floor.v3.json of the main branch: a root below it is refused")
	approved := fs.String("approved", "", "<seq>:<sha256> of the root this run has made: no other is taken")
	out := fs.String("out", "dist", "the directory of the freshness")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *rootFile == "" || *floorPath == "" && *approved == "" {
		return errors.New("-root and -floor or -approved, or both of them, are required")
	}
	root, sha256, err := c.readRoot(*rootFile, *key)
	if err != nil {
		return err
	}
	behind, err := checkApproved(floor{Seq: root.Seq, SHA256: sha256}, *floorPath, *approved)
	if err != nil {
		return err
	}
	online, err := c.secret(timestampSecret)
	if err != nil {
		return err
	}
	now := c.now()
	signed, err := trustdoc.SignTimestamp(root, sha256, online, now)
	if err != nil {
		return err
	}
	files := trustdoc.Files{trustdoc.TimestampFile: signed.Body, trustdoc.TimestampFile + trustdoc.SigSuffix: signed.Sig}
	if err := files.Write(*out); err != nil {
		return err
	}
	stamp, err := trustdoc.OpenTimestamp(root, sha256, signed, now)
	if err != nil {
		return err
	}
	return json.NewEncoder(c.out).Encode(freshness{Seq: stamp.Seq, Expires: stamp.Expires, RootSeq: root.Seq, RootSHA256: sha256,
		RootExpires: root.Expires, RootDays: int(root.Until(now).Hours() / 24), FloorBehind: behind})
}

// readRoot reads a root the catalog's key signed, and the sha256 of its bytes.
func (c command) readRoot(file, key string) (trustdoc.Root, string, error) {
	pub, err := parseKey(key)
	if err != nil {
		return trustdoc.Root{}, "", err
	}
	if filepath.Base(file) != trustdoc.RootFile {
		return trustdoc.Root{}, "", fmt.Errorf("-root: want %s", trustdoc.RootFile)
	}
	files, err := trustdoc.ReadFiles(filepath.Dir(file))
	if err != nil {
		return trustdoc.Root{}, "", err
	}
	signed, err := files.Signed(trustdoc.RootFile)
	if err != nil {
		return trustdoc.Root{}, "", err
	}
	root, err := trustdoc.Catalog.OpenRoot(signed, pub, c.now())
	return root, trustdoc.SHA256(signed.Body), err
}

// checkApproved wants a root a reviewer has approved. That the catalog's key signed it does not say
// so: it signed last year's as well, and a run that approved one can be started again when a newer
// one is out, hence the floor next to approved. behind is that the floor in Git is not this root yet.
func checkApproved(root floor, floorPath, approved string) (behind bool, err error) {
	check := floor.check
	if approved != "" {
		want, err := parseApproved(approved)
		if err != nil {
			return false, err
		}
		if want != root {
			return false, fmt.Errorf("the root has seq %d and sha256 %s, and another one was approved: %s", root.Seq, root.SHA256, approved)
		}
		if floorPath == "" {
			return false, nil
		}
		check = floor.checkOwn
	}
	f, err := readFloor(floorPath)
	if err != nil {
		return false, err
	}
	return root.Seq > f.Seq, check(f, root)
}
