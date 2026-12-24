package trustdoc

import (
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addontrust"
)

const rotationsMax = 64

// Publisher is publisher.<ns>.json: the publisher's key now and the rotations that led to it,
// oldest first, each signed by the key before it. One who never changed his key needs no such file,
// and is a Publisher without rotations here all the same (NewPublisher).
type Publisher struct {
	Format    int        `json:"format" strict:"required"`
	NS        string     `json:"ns" strict:"required"`
	Key       string     `json:"key" strict:"required"`
	Rotations []Rotation `json:"rotations" strict:"required"`
	// OwnerID is the number of the owner on GitHub the ns belongs to, the registry's alone.
	OwnerID int64 `json:"owner_id,omitempty"`
}

// Rotation is a rotation document as it was signed, and its signature, both as base64.
type Rotation struct {
	Doc string `json:"doc" strict:"required"`
	Sig string `json:"sig" strict:"required"`
}

// RotateDoc is mikan.publisher.rotate.json: the key of the old fingerprint hands ns to the new key.
type RotateDoc struct {
	Format int    `json:"format" strict:"required"`
	NS     string `json:"ns" strict:"required"`
	OldFP  string `json:"old_fp" strict:"required"`
	NewKey string `json:"new_key" strict:"required"`
	Seq    int64  `json:"seq" strict:"required"`
	At     string `json:"at" strict:"required"`
}

// NewPublisher is the publisher ns with his first key.
func NewPublisher(ns, key string) Publisher {
	return Publisher{Format: format, NS: ns, Key: key, Rotations: []Rotation{}}
}

// needsDoc says whether the publisher has more to tell than an addon's doc says of him.
func (p Publisher) needsDoc() bool { return len(p.Rotations) > 0 || p.OwnerID != 0 }

// ReadRotation reads a rotation document without its signature.
func ReadRotation(body []byte, now time.Time) (RotateDoc, error) {
	var d RotateDoc
	if err := decode(RotateFile, body, smallMax, &d); err != nil {
		return d, err
	}
	return d, firstFlaw(
		need(d.Format == format, "/format", "want 3"),
		matches("/ns", d.NS, formNS),
		matches("/old_fp", d.OldFP, formFingerprint),
		checkKey("/new_key", d.NewKey),
		checkSeq("/seq", d.Seq),
		checkRotatedAt(d.At, now),
	).of(RotateFile)
}

func checkRotatedAt(at string, now time.Time) *flaw {
	if f := checkTime("/at", at); f != nil {
		return f
	}
	return need(!timeOf(at).After(now.Add(clockSkew)), "/at", "it is ahead of now")
}

// Rotate is the publisher once more, with his key changed by the rotation s that the key he has now
// signed.
func (p Publisher) Rotate(s Signed, now time.Time) (Publisher, error) {
	d, err := ReadRotation(s.Body, now)
	if err != nil {
		return p, err
	}
	old, err := addontrust.ParsePublisherKey(p.Key)
	if err != nil {
		return p, err
	}
	if _, err := s.verify(addontrust.ContextPublisherRotate, old); err != nil {
		return p, fmt.Errorf("%s: not signed by %s, the key of %s now: %w", RotateFile, addontrust.Fingerprint(old), p.NS, err)
	}
	next := p
	next.Key = d.NewKey
	next.Rotations = append(slices.Clone(p.Rotations), Rotation{
		Doc: base64.StdEncoding.EncodeToString(s.Body), Sig: strings.TrimRight(string(s.Sig), " \t\r\n")})
	return next, next.checkChain(now)
}

// openPublisher reads the publisher's doc an addon's doc names.
func (o Origin) openPublisher(ref PublisherRef, body []byte, now time.Time) (Publisher, error) {
	var p Publisher
	if sum := SHA256(body); sum != ref.DocSHA256 {
		return p, fmt.Errorf("%s: sha256 %s, the doc of an addon has %s", ref.Doc, sum, ref.DocSHA256)
	}
	if err := decode(ref.Doc, body, publisherMax, &p); err != nil {
		return p, err
	}
	err := firstFlaw(
		need(p.Format == format, "/format", "want 3"),
		need(p.NS == ref.NS, "/ns", "not the namespace of the addon"),
		need(p.Key == ref.Key, "/key", "not the key of the addon's doc"),
		need(!o.catalog || p.OwnerID == 0, "/owner_id", "the registry's alone"),
		need(o.catalog || p.OwnerID >= 1 && p.OwnerID <= seqMax, "/owner_id", "want the number of the owner on GitHub"),
	).of(ref.Doc)
	if err != nil {
		return p, err
	}
	return p, p.checkChain(now)
}

// checkChain checks the rotations: they are of this publisher, go from key to key with a growing
// seq, come back to none and end at the key he has now. The signature of the first one is checked by
// whoever has the first key (signs): the chain knows that key by its fingerprint alone.
func (p Publisher) checkChain(now time.Time) error {
	if len(p.Rotations) > rotationsMax {
		return fmt.Errorf("the publisher %s has over %d rotations", p.NS, rotationsMax)
	}
	left := map[string]bool{} // the keys so far, by fingerprint
	var last RotateDoc
	for i, r := range p.Rotations {
		d, err := r.after(last, now)
		if err != nil {
			return fmt.Errorf("rotation %d of %s: %w", i, p.NS, err)
		}
		left[d.OldFP] = true
		switch {
		case d.NS != p.NS:
			return fmt.Errorf("rotation %d of %s: it is of %s", i, p.NS, d.NS)
		case left[fingerprintOf(d.NewKey)]:
			return fmt.Errorf("rotation %d of %s: it goes back to a key the publisher left", i, p.NS)
		}
		last = d
	}
	if len(p.Rotations) > 0 && last.NewKey != p.Key {
		return fmt.Errorf("the rotations of %s end at another key than his", p.NS)
	}
	return nil
}

// after reads the rotation that follows last, which has no key when this is the first.
func (r Rotation) after(last RotateDoc, now time.Time) (RotateDoc, error) {
	s, err := r.signed()
	if err != nil {
		return RotateDoc{}, err
	}
	d, err := ReadRotation(s.Body, now)
	if err != nil || last.NewKey == "" {
		return d, err
	}
	switch {
	case d.Seq <= last.Seq:
		return d, fmt.Errorf("seq %d after %d", d.Seq, last.Seq)
	case d.OldFP != fingerprintOf(last.NewKey):
		return d, errors.New("it begins with another key than the one before it ends with")
	}
	_, err = s.verify(addontrust.ContextPublisherRotate, parseKeys([]string{last.NewKey})...)
	return d, err
}

func (r Rotation) signed() (Signed, error) {
	body, err := base64.StdEncoding.Strict().DecodeString(r.Doc)
	if err != nil || strings.ContainsAny(r.Doc, "\r\n") {
		return Signed{}, errors.New("want base64 on one line")
	}
	if _, err := addontrust.ParseSig(r.Sig); err != nil {
		return Signed{}, err
	}
	return Signed{Body: body, Sig: []byte(r.Sig)}, nil
}

// signs refuses a key that is neither the publisher's now nor one he rotated from: a version stays
// what it was when its publisher changes the key.
func (p Publisher) signs(key ed25519.PublicKey) error {
	if KeyText(key) == p.Key {
		return nil
	}
	for _, r := range p.Rotations {
		s, err := r.signed()
		if err != nil {
			return err
		}
		var d RotateDoc
		if err := decode(RotateFile, s.Body, smallMax, &d); err != nil {
			return err
		}
		if d.OldFP == addontrust.Fingerprint(key) {
			_, err := s.verify(addontrust.ContextPublisherRotate, key)
			return err
		}
	}
	return fmt.Errorf("%s is no key of %s", addontrust.Fingerprint(key), p.NS)
}
