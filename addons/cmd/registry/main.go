// Command registry keeps the registry of community addons on protocol v3, which lies under v3/ of
// getmikan/marketplace-community, for the workflow there. internal/registry says what is in it and by
// which rules.
//
//	GITHUB_TOKEN=… registry sync -root registry -registry getmikan/marketplace-community -base <sha> [-dry-run]
//	    reads the repositories the registry has addons of and those with the topic mikan-addon,
//	    commits to main what may go there by itself and opens or brings up to date the pull requests
//	    for the rest. It says what it made of every repository in the log and the run's summary
//	registry check -root registry [-previous DIR]
//	    says whether a release can be made of a checkout, for a pull request: no key is needed. With
//	    DIR, the files of the last release, also whether its addons and versions stay what they were
//	MARKETPLACE_COMMUNITY_KEY=… registry build -root registry -previous DIR -out dist [-first]
//	    signs the release: DIR has the files of the last one, whose number the root goes on from.
//	    The very first release has none and says so with -first
//	registry same dist/index.v3.json previous/index.v3.json
//	    prints "same" when the two roots list the same, else "changed". The number and the term of a
//	    root do not count: with "same" the new root and its .sig alone go into the last release
//	registry verify DIR
//	    checks a published release as a server does, down to every manifest
package main

import (
	"context"
	"crypto/ed25519"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addontrust"

	"github.com/getmikan/marketplace/addons/internal/github"
	"github.com/getmikan/marketplace/addons/internal/registry"
)

// What the program takes from the environment: the registry's key, a PEM (PKCS#8) of an Ed25519 key,
// the token of the workflow and the file of the run's summary.
const (
	keySecret   = "MARKETPLACE_COMMUNITY_KEY"
	tokenSecret = "GITHUB_TOKEN"
	summaryFile = "GITHUB_STEP_SUMMARY"
)

// command is a run of the program, with what it takes from outside.
type command struct {
	now    func() time.Time
	env    func(string) string
	out    io.Writer
	github func(token, registry string) *github.Client
}

func main() {
	c := command{now: time.Now, env: os.Getenv, out: os.Stdout, github: github.New}
	if err := c.run(context.Background(), os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "registry:", registry.Line(err.Error()))
		os.Exit(1)
	}
}

func (c command) run(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return errors.New("usage: registry sync|check|build|same|verify …")
	}
	switch args[0] {
	case "sync":
		return c.sync(ctx, args[1:])
	case "check":
		return c.check(args[1:])
	case "build":
		return c.build(args[1:])
	case "same":
		return c.same(args[1:])
	case "verify":
		return c.verify(args[1:])
	}
	return fmt.Errorf("unknown command %q", args[0])
}

// rootFlag and keyFlag are the flags several commands share.
func rootFlag(fs *flag.FlagSet) *string {
	return fs.String("root", ".", "a checkout of the registry")
}

func keyFlag(fs *flag.FlagSet) *string {
	return fs.String("key", registry.PublicKey, "the registry's public key, as catalog fingerprint prints one; a dry run has its own")
}

func parseKey(text string) (ed25519.PublicKey, error) {
	key, err := addontrust.ParsePublisherKey(text)
	if err != nil {
		return nil, fmt.Errorf("-key: %w", err)
	}
	return key, nil
}

func (c command) say(format string, args ...any) {
	fmt.Fprintln(c.out, registry.Line(fmt.Sprintf(format, args...)))
}
