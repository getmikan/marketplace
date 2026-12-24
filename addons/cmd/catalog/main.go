// Command catalog plans, builds and signs the catalog of addon protocol v3, for
// .github/workflows/release.yml and timestamp.yml. Run it from addons/.
//
//	catalog plan -previous DIR -base TAG -out plan.json [-first]
//	    says what images to build and whether a release is due: DIR has the files of the last
//	    release, whose Git tag is TAG. Until v3 is published it plans nothing without -first
//	GH_TOKEN=… catalog check [-previous DIR | -offline]
//	    holds the addons to what mikan's contract lets each be, asks GitHub about the commit of the
//	    bot, and prints what a new version asks for that the last release did not
//	MARKETPLACE_CATALOG_KEY=… MARKETPLACE_PUBLISHER_KEY=… catalog build \
//	    -plan plan.json -previous DIR -digest yookassa=sha256:… -commit SHA -out dist
//	    signs the manifests of the new versions and the root over them, and prints the line of
//	    root-floor.v3.json for it
//	catalog copy -previous DIR -out dist
//	    puts the files of the last release there as they are, but for the freshness, for a release
//	    of the catalog of protocol v2 alone, and prints the same line
//	MARKETPLACE_TIMESTAMP_KEY=… catalog timestamp -root dist/index.v3.json -approved 7:<sha256> -floor root-floor.v3.json -out dist
//	MARKETPLACE_TIMESTAMP_KEY=… catalog timestamp -root latest/index.v3.json -floor root-floor.v3.json -out dist
//	    signs the freshness of a root the reviewer approved: the very one the run has made, or for
//	    the daily run any that is not below the root in Git
//	catalog verify DIR
//	    checks a published release as a server does, down to every manifest
//	catalog fingerprint < pub.pem
//	    prints a public key as the documents write it, and its fingerprint
package main

import (
	"crypto/ed25519"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addontrust"

	"github.com/getmikan/marketplace/addons/internal/github"
	"github.com/getmikan/marketplace/addons/internal/trustdoc"
)

// The secrets, each a PEM (PKCS#8) of an Ed25519 key.
const (
	catalogSecret   = "MARKETPLACE_CATALOG_KEY"
	publisherSecret = "MARKETPLACE_PUBLISHER_KEY"
	timestampSecret = "MARKETPLACE_TIMESTAMP_KEY"
)

// tokenSecret is the workflow's token, for reading GitHub.
const tokenSecret = "GH_TOKEN"

// command is a run of the program, with what it takes from outside.
type command struct {
	now func() time.Time
	env func(string) string
	in  io.Reader
	out io.Writer
	// changed gives the files under root that differ between base, a tag or a commit, and HEAD.
	changed func(root, base string) ([]string, error)
	github  func(token string) *github.Client
}

func main() {
	c := command{now: time.Now, env: os.Getenv, in: os.Stdin, out: os.Stdout, changed: gitChanged,
		github: func(token string) *github.Client { return github.New(token, "") }}
	if err := c.run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "catalog:", err)
		os.Exit(1)
	}
}

func (c command) run(args []string) error {
	if len(args) == 0 {
		return errors.New("usage: catalog plan|check|build|copy|timestamp|verify|fingerprint …")
	}
	switch args[0] {
	case "plan":
		return c.plan(args[1:])
	case "check":
		return c.check(args[1:])
	case "build":
		return c.build(args[1:])
	case "copy":
		return c.copy(args[1:])
	case "timestamp":
		return c.timestamp(args[1:])
	case "verify":
		return c.verify(args[1:])
	case "fingerprint":
		return c.fingerprint(args[1:])
	}
	return fmt.Errorf("unknown command %q", args[0])
}

// rootFlag and keyFlag are the flags several commands share.
func rootFlag(fs *flag.FlagSet) *string {
	return fs.String("dir", ".", "the directory of the module, addons/")
}

func keyFlag(fs *flag.FlagSet) *string {
	return fs.String("key", trustdoc.CatalogKey, "the catalog's public key, as fingerprint prints it; a dry run has its own")
}

// secret reads a private key from the environment.
func (c command) secret(name string) (ed25519.PrivateKey, error) {
	key, err := trustdoc.PrivateKey(c.env(name))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	return key, nil
}

func parseKey(text string) (ed25519.PublicKey, error) {
	key, err := addontrust.ParsePublisherKey(text)
	if err != nil {
		return nil, fmt.Errorf("-key: %w", err)
	}
	return key, nil
}
