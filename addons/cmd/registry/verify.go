package main

import (
	"errors"
	"flag"

	"github.com/getmikan/marketplace/addons/internal/trustdoc"
)

// verify checks a release as a server does: the root, the docs and every manifest they lead to. No
// file may be missing, and none may be there that nothing leads to. The index of protocol v2 in the
// same release is not looked at.
func (c command) verify(args []string) error {
	fs := flag.NewFlagSet("verify", flag.ContinueOnError)
	key := keyFlag(fs)
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return errors.New("usage: registry verify [-key ed25519:…] DIR")
	}
	pub, err := parseKey(*key)
	if err != nil {
		return err
	}
	files, err := trustdoc.ReadFiles(fs.Arg(0))
	if err != nil {
		return err
	}
	set, err := trustdoc.Registry.OpenSet(files, pub, c.now())
	if err != nil {
		return err
	}
	if err := set.Root.CheckCurrent(c.now()); err != nil {
		return err
	}
	if err := set.CheckOnly(files); err != nil {
		return err
	}
	c.say("ok: root %d until %s", set.Root.Seq, set.Root.Expires)
	for _, e := range set.Root.Addons {
		c.say("ok: %s %s", e.Ref, e.Summary.Version)
	}
	return nil
}
