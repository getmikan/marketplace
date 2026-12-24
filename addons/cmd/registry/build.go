package main

import (
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"path/filepath"

	"github.com/getmikan/marketplace/addons/internal/registry"
	"github.com/getmikan/marketplace/addons/internal/trustdoc"
)

// check says whether a release can be made of the checkout, by all the rules of build.
func (c command) check(args []string) error {
	fs := flag.NewFlagSet("check", flag.ContinueOnError)
	root, key := rootFlag(fs), keyFlag(fs)
	previous := fs.String("previous", "", "the directory with the files of the last release, to see that its addons and their versions are what they were")
	if err := fs.Parse(args); err != nil {
		return err
	}
	tree, err := registry.Load(*root)
	if err != nil {
		return err
	}
	if err := tree.Check(c.now()); err != nil {
		return err
	}
	if *previous != "" {
		last, err := c.lastRoot(*previous, *key)
		if err != nil {
			return err
		}
		if last != nil {
			if err := checkLast(tree, *previous, *last); err != nil {
				return err
			}
		}
	}
	c.sayUnlisted(tree)
	c.say("ok")
	return nil
}

func (c command) build(args []string) error {
	fs := flag.NewFlagSet("build", flag.ContinueOnError)
	root, key := rootFlag(fs), keyFlag(fs)
	previous := fs.String("previous", "", "the directory with the files of the last release")
	out := fs.String("out", "dist", "the directory of the release")
	first := fs.Bool("first", false, "the registry of v3 has never been released")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *previous == "" {
		return errors.New("-previous is required")
	}
	tree, err := registry.Load(*root)
	if err != nil {
		return err
	}
	last, err := c.lastRoot(*previous, *key)
	if err != nil {
		return err
	}
	if last != nil {
		if err := checkLast(tree, *previous, *last); err != nil {
			return err
		}
	}
	files, err := c.release(tree, last, *first, *key)
	if err != nil {
		return err
	}
	if err := files.Write(*out); err != nil {
		return err
	}
	c.sayUnlisted(tree)
	c.say("made %d files of the registry", len(files))
	return nil
}

// release signs the release after the one with the root last, nil for none. A last release that is
// not there may as well be one that did not download: a root numbered from 1 again would be refused by
// every server that has seen a later one, so only -first makes it.
func (c command) release(tree *registry.Tree, last *trustdoc.Root, first bool, key string) (trustdoc.Files, error) {
	signer, err := trustdoc.PrivateKey(c.env(keySecret))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", keySecret, err)
	}
	if trustdoc.KeyText(trustdoc.PublicOf(signer)) != key {
		return nil, errors.New(keySecret + " is not the key of the registry: no server would take what it signs")
	}
	seq := int64(1)
	switch {
	case last == nil && !first:
		return nil, errors.New("the last release has no registry of v3: the very first one takes -first")
	case last != nil && first:
		return nil, fmt.Errorf("the registry of v3 is out already, with root %d: -first is for the very first release", last.Seq)
	case last != nil:
		seq = last.Seq + 1
	}
	return tree.Publish(seq, signer, c.now())
}

// checkLast holds the tree to the release in dir, whose root is last.
func checkLast(tree *registry.Tree, dir string, last trustdoc.Root) error {
	if err := tree.CheckGone(last); err != nil {
		return err
	}
	for _, e := range last.Addons {
		body, err := trustdoc.ReadFile(filepath.Join(dir, e.Doc), docMax)
		if err != nil {
			return fmt.Errorf("the last release: %w", err)
		}
		addon, err := trustdoc.Registry.OpenAddon(e, body)
		if err != nil {
			return fmt.Errorf("the last release: %w", err)
		}
		if err := tree.CheckKept(addon); err != nil {
			return err
		}
	}
	return nil
}

func (c command) sayUnlisted(tree *registry.Tree) {
	for _, version := range tree.Unlisted() {
		c.say("note: %s is revoked, and the registry does not have that version now", version)
	}
}

// lastRoot is the root of the release in dir, nil when there is none.
func (c command) lastRoot(dir, key string) (*trustdoc.Root, error) {
	root, err := c.readRoot(filepath.Join(dir, trustdoc.RootFile), key)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	return root, err
}

// readRoot reads a root the key of the registry signed, with its .sig. One past its end is read too:
// the next release goes on from it. The error is fs.ErrNotExist when neither file is there.
func (c command) readRoot(file, key string) (*trustdoc.Root, error) {
	pub, err := parseKey(key)
	if err != nil {
		return nil, err
	}
	body, err := trustdoc.ReadFile(file, docMax)
	if err != nil {
		return nil, err
	}
	sig, err := trustdoc.ReadFile(file+trustdoc.SigSuffix, docMax)
	if err != nil {
		return nil, fmt.Errorf("%s is there without its signature: %v", file, err)
	}
	root, err := trustdoc.Registry.OpenRoot(trustdoc.Signed{Body: body, Sig: sig}, pub, c.now())
	return &root, err
}

// docMax bounds the file of a root and that of an addon's doc.
const docMax = 1 << 20
