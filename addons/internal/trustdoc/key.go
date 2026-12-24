package trustdoc

import (
	"crypto/ed25519"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"fmt"

	"github.com/Miroshka000/mikan/sdk/addon-go/addontrust"
)

// CatalogKey is the public half of the catalog's key, the same one the catalog of protocol v2 is
// signed with: mikan's internal/release.CatalogKey.
const CatalogKey = "ed25519:MCowBQYDK2VwAyEAZ4QfL07dI/IRReSe6Gr76UcxxPoy4i2GiClBv8RcNuo="

// PrivateKey reads a PEM PKCS#8 Ed25519 private key, as the secrets of the environments hold it.
// Its errors name nothing of the text: they go to the log of a public run.
func PrivateKey(pemText string) (ed25519.PrivateKey, error) {
	if pemText == "" {
		return nil, errors.New("it is not set")
	}
	block, _ := pem.Decode([]byte(pemText))
	if block == nil || block.Type != "PRIVATE KEY" {
		return nil, errors.New("want the PEM of a private key (PKCS#8)")
	}
	k, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, errors.New("the PEM holds no private key that can be read")
	}
	key, ok := k.(ed25519.PrivateKey)
	if !ok {
		return nil, errors.New("not an Ed25519 key")
	}
	return key, nil
}

// PublicKey reads a PEM of the public half of an Ed25519 key.
func PublicKey(pemText []byte) (ed25519.PublicKey, error) {
	block, _ := pem.Decode(pemText)
	switch {
	case block == nil:
		return nil, errors.New("want the PEM of a public key")
	case block.Type != "PUBLIC KEY":
		return nil, errors.New("this is no public key: make one with openssl pkey -in key.pem -pubout, and keep the private one to yourself")
	}
	k, err := x509.ParsePKIXPublicKey(block.Bytes)
	if err != nil {
		return nil, errors.New("the PEM holds no public key that can be read")
	}
	key, ok := k.(ed25519.PublicKey)
	if !ok {
		return nil, errors.New("not an Ed25519 key")
	}
	return key, nil
}

// KeyText is key as the documents write it; addontrust.ParsePublisherKey reads it.
func KeyText(key ed25519.PublicKey) string {
	der, err := x509.MarshalPKIXPublicKey(key)
	if err != nil {
		panic(err) // of an Ed25519 key it never fails
	}
	return "ed25519:" + base64.StdEncoding.EncodeToString(der)
}

// PublicOf is the public half of key.
func PublicOf(key ed25519.PrivateKey) ed25519.PublicKey { return key.Public().(ed25519.PublicKey) }

// fingerprintOf is the fingerprint of a key checkKey has passed.
func fingerprintOf(key string) string {
	pub, _ := addontrust.ParsePublisherKey(key) // checked
	return addontrust.Fingerprint(pub)
}

// Signed is a document and the .sig file next to it.
type Signed struct{ Body, Sig []byte }

// sign signs body in ctx.
func sign(ctx addontrust.Context, key ed25519.PrivateKey, body []byte) (Signed, error) {
	sig, err := addontrust.Sign(ctx, key, body)
	if err != nil {
		return Signed{}, err
	}
	return Signed{Body: body, Sig: []byte(base64.StdEncoding.EncodeToString(sig) + "\n")}, nil
}

// verify checks the signature of s in ctx by one of keys and gives that key.
func (s Signed) verify(ctx addontrust.Context, keys ...ed25519.PublicKey) (ed25519.PublicKey, error) {
	if len(s.Sig) > sigMax {
		return nil, fmt.Errorf("the signature is over %d bytes", sigMax)
	}
	sig, err := addontrust.ParseSigFile(s.Sig)
	if err != nil {
		return nil, err
	}
	err = errors.New("no key to check the signature with")
	for _, key := range keys {
		if err = addontrust.Verify(ctx, key, s.Body, sig); err == nil {
			return key, nil
		}
	}
	return nil, err
}
