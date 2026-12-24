package main

import (
	"errors"
	"flag"
	"fmt"

	"github.com/getmikan/marketplace/addons/internal/trustdoc"
)

// verify checks a release as a server does: the root, its freshness, the docs and every manifest
// they lead to. No file may be missing, and none may be there that nothing leads to.
func (c command) verify(args []string) error {
	fs := flag.NewFlagSet("verify", flag.ContinueOnError)
	key := keyFlag(fs)
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return errors.New("usage: catalog verify [-key ed25519:…] DIR")
	}
	pub, err := parseKey(*key)
	if err != nil {
		return err
	}
	files, err := trustdoc.ReadFiles(fs.Arg(0))
	if err != nil {
		return err
	}
	set, err := trustdoc.Catalog.OpenSet(files, pub, c.now())
	if err != nil {
		return err
	}
	if err := set.Root.CheckCurrent(c.now()); err != nil {
		return err
	}
	if err := set.CheckOnly(files); err != nil {
		return err
	}
	stamp, err := set.OpenTimestamp(files, c.now())
	if err != nil {
		return err
	}
	fmt.Fprintf(c.out, "ok: root %d until %s, fresh until %s\n", set.Root.Seq, set.Root.Expires, stamp.Expires)
	for _, e := range set.Root.Addons {
		for _, v := range set.Addons[e.Ref].Versions {
			fmt.Fprintf(c.out, "ok: %s %s %s\n", e.Ref, v.Version, v.Digest)
		}
	}
	return nil
}
