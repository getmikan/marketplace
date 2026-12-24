package main

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"slices"

	"github.com/Miroshka000/mikan/sdk/addon-go/addontrust"
)

const (
	// releasesURL is where mikan publishes its releases, the spec assets among them.
	releasesURL = "https://github.com/Miroshka000/mikan/releases/download/"
	// assetMax and sigMax bound what is read of an answer. The asset of 3.0 is 300 KiB.
	assetMax = 8 << 20
	sigMax   = 1 << 10
)

// releaseKeys are the public halves of mikan's release keys (internal/release.ReleaseKeys there):
// raw Ed25519 in base64. A spare key is one more line, put here before mikan signs with it.
var releaseKeys = []string{
	"J4DbLqhnFdx8ncEiF4BQOW1aucukNCCgMhcZ18pCWFw=",
}

// tagName is a tag of a spec asset, with the version its signature names.
var tagName = regexp.MustCompile(`^addon-spec-([0-9]+\.[0-9]+(?:-rc\.[1-9][0-9]*)?)$`)

// publisher is where the assets come from and the keys that sign them.
type publisher struct {
	url  string
	keys []ed25519.PublicKey
}

// releases is mikan's own.
func releases() publisher {
	p := publisher{url: releasesURL}
	for _, text := range releaseKeys {
		key, err := base64.StdEncoding.DecodeString(text)
		if err != nil || len(key) != ed25519.PublicKeySize {
			panic("specasset: a release key of the build is no Ed25519 key")
		}
		p.keys = append(p.keys, key)
	}
	return p
}

// asset downloads the asset of a tag and checks its signature.
func (p publisher) asset(ctx context.Context, tag string) ([]byte, error) {
	name := tagName.FindStringSubmatch(tag)
	if name == nil {
		return nil, fmt.Errorf("%q is no tag of a spec asset, addon-spec-3.0-rc.1 or addon-spec-3.0", tag)
	}
	file := p.url + tag + "/" + tag + ".tgz"
	body, err := download(ctx, file, assetMax)
	if err != nil {
		return nil, err
	}
	sigFile, err := download(ctx, file+".sig", sigMax)
	if err != nil {
		return nil, err
	}
	if err := p.verify(name[1], body, sigFile); err != nil {
		return nil, fmt.Errorf("%s: %w", tag, err)
	}
	return body, nil
}

// verify checks the signature of an asset (cmd/mikan-release of mikan): it covers a line with the
// version and then the bytes, so the asset of one version does not pass for another's.
func (p publisher) verify(version string, asset, sigFile []byte) error {
	sig, err := addontrust.ParseSigFile(sigFile)
	if err != nil {
		return err
	}
	signed := append([]byte("mikan addon spec "+version+"\n"), asset...)
	if !slices.ContainsFunc(p.keys, func(key ed25519.PublicKey) bool { return ed25519.Verify(key, signed, sig) }) {
		return errors.New("no release key of mikan signed this asset for this version")
	}
	return nil
}

// download reads an answer of at most limit bytes.
func download(ctx context.Context, url string, limit int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s: %s", url, res.Status)
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", url, err)
	}
	if int64(len(body)) > limit {
		return nil, fmt.Errorf("%s: more than %d bytes", url, limit)
	}
	return body, nil
}
