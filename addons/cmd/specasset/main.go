// Command specasset keeps addons/spec to the spec asset of mikan (§4.5 of the addons v3 spec):
// the files of the addon contract the catalog and the registry go by. They are in git, so a
// change of the rules shows in a pull request and the tests need no network. Run it from addons/.
//
//	go run ./cmd/specasset -tag addon-spec-3.0-rc.1
//	go run ./cmd/specasset -check
//
// -tag downloads the asset of a release of mikan, checks its signature, writes the files the
// marketplace reads and names the tag and the sha256 in spec/SOURCE. -check, which CI runs,
// downloads the asset SOURCE names and compares the files with it.
//
// An asset mikan has not published is taken from a file, by the sha256 mikan keeps in
// spec/addons/asset.sha256 at the commit it was made from. Nothing signs such an asset, so
// SOURCE names the commit, and -check has nothing to compare with unless it gets the file too:
//
//	go run ./cmd/specasset -asset addon-spec-3.0-rc.1.tgz -sha256 <hex> -commit <sha>
//	go run ./cmd/specasset -check -asset addon-spec-3.0-rc.1.tgz
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"time"
)

// deadline bounds the whole run: two small files from a release of GitHub.
const deadline = 2 * time.Minute

func main() {
	ctx, cancel := context.WithTimeout(context.Background(), deadline)
	defer cancel()
	if err := run(ctx, os.Args[1:], releases(), os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "specasset:", err)
		os.Exit(1)
	}
}

// options are the flags of a run.
type options struct {
	tag, asset, sum, commit, dir string
	check                        bool
}

func parseOptions(args []string) (options, error) {
	var o options
	fs := flag.NewFlagSet("specasset", flag.ContinueOnError)
	fs.StringVar(&o.tag, "tag", "", "write the files of the asset of this tag of mikan, addon-spec-<version>")
	fs.StringVar(&o.asset, "asset", "", "a local asset instead of a published one")
	fs.StringVar(&o.sum, "sha256", "", "with -asset: the sha256 mikan keeps for it in spec/addons/asset.sha256")
	fs.StringVar(&o.commit, "commit", "", "with -asset: the commit of mikan it was made from")
	fs.BoolVar(&o.check, "check", false, "compare the files with the asset SOURCE names, write nothing")
	fs.StringVar(&o.dir, "dir", "spec", "the directory of the files")
	if err := fs.Parse(args); err != nil {
		return o, err
	}
	written := o.sum != "" || o.commit != ""
	switch {
	case fs.NArg() != 0,
		o.check && (o.tag != "" || written),
		!o.check && (o.tag == "") == (o.asset == ""),
		!o.check && o.tag != "" && written,
		!o.check && o.asset != "" && (o.sum == "" || o.commit == ""):
		return o, errors.New("want one of: -tag T; -asset FILE -sha256 HEX -commit SHA; -check [-asset FILE]")
	}
	return o, nil
}

func run(ctx context.Context, args []string, from publisher, out io.Writer) error {
	o, err := parseOptions(args)
	if err != nil {
		return err
	}
	if o.check {
		return check(ctx, o, from, out)
	}
	return write(ctx, o, from, out)
}

// write puts the files of an asset and their SOURCE into the directory, once all of them are read.
func write(ctx context.Context, o options, from publisher, out io.Writer) error {
	src, asset, err := next(ctx, o, from)
	if err != nil {
		return err
	}
	files, err := unpack(asset)
	if err != nil {
		return err
	}
	if err := writeFiles(o.dir, files, src); err != nil {
		return err
	}
	fmt.Fprintf(out, "%s: %d files, sha256 %s\n", src.name(), len(files), src.SHA256)
	return nil
}

// next is the asset to write and its source: a published one, or a file with what the flags say of it.
func next(ctx context.Context, o options, from publisher) (source, []byte, error) {
	if o.tag == "" {
		src := source{Commit: o.commit, SHA256: o.sum}
		asset, err := localAsset(o.asset, src)
		return src, asset, err
	}
	asset, err := from.asset(ctx, o.tag)
	if err != nil {
		return source{}, nil, err
	}
	src := source{Tag: o.tag, SHA256: sumOf(asset)}
	return src, asset, sameTagSameAsset(o.dir, src)
}

// check compares the files with the asset SOURCE names.
func check(ctx context.Context, o options, from publisher, out io.Writer) error {
	src, err := readSource(o.dir)
	if err != nil {
		return err
	}
	var asset []byte
	switch {
	case o.asset != "":
		asset, err = localAsset(o.asset, src)
	case src.Tag == "":
		return fmt.Errorf("SOURCE names %s, of which mikan has published no asset: give the file with -asset", src.name())
	default:
		if asset, err = from.asset(ctx, src.Tag); err == nil {
			err = src.pins(asset)
		}
	}
	if err != nil {
		return err
	}
	files, err := unpack(asset)
	if err != nil {
		return err
	}
	if err := compareFiles(o.dir, files); err != nil {
		return err
	}
	fmt.Fprintf(out, "%s: %d files are those of the asset\n", src.name(), len(files))
	return nil
}
