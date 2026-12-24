package main

import (
	"crypto/ed25519"
	"errors"

	"github.com/getmikan/marketplace/addons/internal/trustdoc"
)

// signers are the two keys of a build.
type signers struct{ catalog, publisher ed25519.PrivateKey }

// signers reads the keys of a build. The catalog's must be the one the servers know, key: a
// release signed with another would reach nobody.
func (c command) signers(key string) (signers, error) {
	var s signers
	var err error
	if s.catalog, err = c.secret(catalogSecret); err != nil {
		return s, err
	}
	if s.publisher, err = c.secret(publisherSecret); err != nil {
		return s, err
	}
	if s.catalogText() != key {
		return s, errors.New(catalogSecret + " is " + fingerprint(s.catalogText()) + ", and the catalog's key is " + fingerprint(key))
	}
	if s.catalog.Equal(s.publisher) {
		return s, errors.New(publisherSecret + " is the key of the catalog: the two must differ")
	}
	return s, nil
}

func (s signers) catalogText() string   { return trustdoc.KeyText(trustdoc.PublicOf(s.catalog)) }
func (s signers) publisherText() string { return trustdoc.KeyText(trustdoc.PublicOf(s.publisher)) }
