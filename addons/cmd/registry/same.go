package main

import (
	"errors"
	"flag"
	"io/fs"

	"github.com/getmikan/marketplace/addons/internal/registry"
)

// same says whether the new root lists what the old one does. Without an old one everything is new.
func (c command) same(args []string) error {
	flags := flag.NewFlagSet("same", flag.ContinueOnError)
	key := keyFlag(flags)
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 2 {
		return errors.New("usage: registry same [-key ed25519:…] new/index.v3.json old/index.v3.json")
	}
	next, err := c.readRoot(flags.Arg(0), *key)
	if err != nil {
		return err
	}
	last, err := c.readRoot(flags.Arg(1), *key)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err == nil && registry.SameContent(*next, *last) {
		c.say("same")
		return nil
	}
	c.say("changed")
	return nil
}
