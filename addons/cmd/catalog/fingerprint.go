package main

import (
	"errors"
	"fmt"
	"io"

	"github.com/Miroshka000/mikan/sdk/addon-go/addontrust"

	"github.com/getmikan/marketplace/addons/internal/trustdoc"
)

const pemMax = 16 << 10

// fingerprint prints the public key of the PEM on the input as the documents write it, and its
// fingerprint: the owner of a key sends these two and nothing else.
func (c command) fingerprint(args []string) error {
	if len(args) != 0 {
		return errors.New("usage: catalog fingerprint < pub.pem")
	}
	text, err := io.ReadAll(io.LimitReader(c.in, pemMax))
	if err != nil {
		return err
	}
	key, err := trustdoc.PublicKey(text)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(c.out, "%s\n%s\n", trustdoc.KeyText(key), addontrust.Fingerprint(key))
	return err
}
