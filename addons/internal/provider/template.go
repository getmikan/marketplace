package provider

import "bytes"

const (
	// zeroKey is publisher.key of a manifest in the repository. The key, as the digest of the image, is
	// put in when the catalog is built, so an image has the zeros in the manifest it carries.
	zeroKey = "ed25519:MCowBQYDK2VwAyEAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="
	// anyKey stands for it. Nobody goes by the key in an image: the panel and the host have the manifest
	// from the signed catalog. It is the public key of a vector in RFC 8032.
	anyKey = "ed25519:MCowBQYDK2VwAyEAPUAXw+hDiVqStwqnTRt+vJyYLM8uxJaMwM1V8Sr0Zgw="
)

// Manifest is the manifest of an adapter for the SDK, which takes no key of zeros: anybody could sign
// by it. template is mikan.addon.json as it lies in the repository.
func Manifest(template []byte) []byte {
	return bytes.ReplaceAll(template, []byte(zeroKey), []byte(anyKey))
}
