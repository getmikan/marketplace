package trustdoc

import (
	"crypto/ed25519"
	"errors"
	"fmt"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addontrust"
)

const timestampTerm = 7 * day

// Timestamp is timestamp.v3.json, the freshness of a root of the catalog. An online key signs it
// every day, one the root names, and Seq is when it did, in unix seconds.
type Timestamp struct {
	Format      int    `json:"format" strict:"required"`
	Seq         int64  `json:"seq" strict:"required"`
	Expires     string `json:"expires" strict:"required"`
	IndexSeq    int64  `json:"index_seq" strict:"required"`
	IndexSHA256 string `json:"index_sha256" strict:"required"`
}

// SignTimestamp makes the freshness of root, a verified one with the sha256 of its bytes. A key the
// root does not name, or a root that is out of date, is refused: no server would take either.
func SignTimestamp(root Root, rootSHA256 string, key ed25519.PrivateKey, now time.Time) (Signed, error) {
	if err := root.CheckCurrent(now); err != nil {
		return Signed{}, err
	}
	t := Timestamp{Format: format, Seq: now.Unix(), Expires: Time(now.Add(timestampTerm)), IndexSeq: root.Seq, IndexSHA256: rootSHA256}
	body, err := encode(t)
	if err != nil {
		return Signed{}, err
	}
	s, err := sign(addontrust.ContextCatalogTimestamp, key, body)
	if err != nil {
		return Signed{}, err
	}
	if _, err := s.verify(addontrust.ContextCatalogTimestamp, parseKeys(root.TimestampKeys)...); err != nil {
		return Signed{}, fmt.Errorf("the root names no key %s for its freshness: %w", addontrust.Fingerprint(PublicOf(key)), err)
	}
	if _, err := OpenTimestamp(root, rootSHA256, s, now); err != nil {
		return Signed{}, err
	}
	return s, nil
}

// OpenTimestamp reads the freshness of root and refuses one that is not in force.
func OpenTimestamp(root Root, rootSHA256 string, s Signed, now time.Time) (Timestamp, error) {
	if _, err := s.verify(addontrust.ContextCatalogTimestamp, parseKeys(root.TimestampKeys)...); err != nil {
		return Timestamp{}, fmt.Errorf("%s: %w", TimestampFile, err)
	}
	var t Timestamp
	if err := decode(TimestampFile, s.Body, smallMax, &t); err != nil {
		return Timestamp{}, err
	}
	if err := t.check(now).of(TimestampFile); err != nil {
		return Timestamp{}, err
	}
	if t.IndexSeq != root.Seq || t.IndexSHA256 != rootSHA256 {
		return Timestamp{}, errors.New(TimestampFile + ": it is the freshness of another root")
	}
	return t, nil
}

func (t Timestamp) check(now time.Time) *flaw {
	return firstFlaw(
		need(t.Format == format, "/format", "want 3"),
		checkSeq("/seq", t.Seq),
		need(!time.Unix(t.Seq, 0).After(now.Add(clockSkew)), "/seq", "it is a time ahead of now"),
		checkExpires(t.Expires, timestampTerm, now),
		checkNotEnded(t.Expires, now),
		checkSeq("/index_seq", t.IndexSeq),
		matches("/index_sha256", t.IndexSHA256, formHex),
	)
}
