package provider

import (
	"context"
	"crypto/md5"
	"crypto/sha256"
	"encoding/hex"
	"errors"
)

// Alg is how a provider signs its notifications by a secret.
type Alg string

// The algorithms of the adapters. The last two are of payment.provider alone, and the panel checks by
// them only while a notification is in hand, 8 times for each.
const (
	HMACSHA256 Alg = "hmac-sha256"
	// HMACSHA256KeySHA256 is HMAC-SHA256 keyed with the SHA-256 of the secret.
	HMACSHA256KeySHA256 Alg = "hmac-sha256-sha256key"
	// MD5ColonSecret is the MD5 of <data>:<secret>.
	MD5ColonSecret Alg = "md5-colon-secret"
)

var macSizes = map[Alg]int{HMACSHA256: sha256.Size, HMACSHA256KeySHA256: sha256.Size, MD5ColonSecret: md5.Size}

// Verify has the panel check mac, the signature of data by the secret named, in hex of either case. What
// is no signature at all is refused here: anybody may send a notification, and the panel gives an
// adapter 20 requests a second for everything.
func (c *Call) Verify(ctx context.Context, secret string, alg Alg, mac string, data []byte) (bool, error) {
	size, known := macSizes[alg]
	if !known {
		return false, &Error{Code: CodeMisconfigured, reason: errors.New("the adapter checks a signature by an unknown algorithm")}
	}
	if sum, err := hex.DecodeString(mac); err != nil || len(sum) != size {
		return false, nil
	}
	valid, err := c.secrets.Verify(ctx, secret, string(alg), data, mac)
	if err != nil {
		return false, ofPanel(err)
	}
	return valid, nil
}
