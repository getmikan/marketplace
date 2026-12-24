package contract

import (
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"regexp"

	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"
)

// budget is an entry of budgets.yaml.
type budget struct {
	Unit string `json:"unit"`
	Kind string `json:"kind"`
}

// The unit of a budget a manifest may give as a size, and the kinds whose value the admin picks
// at the consent, so that a manifest asks none.
const (
	unitBytes       = "bytes"
	budgetAllowlist = "allowlist"
	budgetRange     = "range"
)

func (b budget) byAdmin() bool { return b.Kind == budgetAllowlist || b.Kind == budgetRange }

// limit is a limit of a scope: what a permission has that does not ask, and the most it may ask.
type limit struct {
	Default amount `json:"default"`
	Max     amount `json:"max"`
}

// amount is a number of a file, a size in bytes; not set for null and for a list.
type amount struct {
	n   int64
	set bool
}

func (a *amount) UnmarshalJSON(b []byte) error {
	if string(b) == "null" || b[0] == '[' {
		return nil
	}
	var l manifest.Limit
	if err := json.Unmarshal(b, &l); err != nil {
		return err
	}
	n, err := amountOf(l)
	*a = amount{n: n, set: err == nil}
	return err
}

// valid wants a maximum of every limit a manifest may ask: without one it could ask any number.
func (l limit) valid(name string, budgets map[string]budget) error {
	b, ok := budgets[name]
	if !ok {
		return fmt.Errorf("the limit %s is no budget", name)
	}
	if !b.byAdmin() && !(l.Max.set && l.Default.set) {
		return fmt.Errorf("the limit %s has no maximum or no default", name)
	}
	return nil
}

// asked is the number a manifest asks for the limit of the name, at most the scope's maximum.
func (r *Rules) asked(s *scope, name string, asks manifest.Limit) (int64, error) {
	l, ok := s.Limits[name]
	if !ok {
		return 0, errors.New("the scope has no such limit")
	}
	b := r.budgets[name]
	if b.byAdmin() {
		return 0, errors.New("the admin picks it at the consent, a manifest asks no number for it")
	}
	if asks.Size != "" && b.Unit != unitBytes {
		return 0, fmt.Errorf("it is a number of %s, not a size", b.Unit)
	}
	n, err := amountOf(asks)
	if err != nil {
		return 0, err
	}
	if n < 0 || n > l.Max.n {
		return 0, fmt.Errorf("at most %d", l.Max.n)
	}
	return n, nil
}

// sizeText is a size of a manifest, such as 1.5GiB. sizeTextMax bounds it before the exact
// arithmetic, which a long number would make the author's to order.
var sizeText = regexp.MustCompile(`^([0-9]+(?:\.[0-9]+)?)(B|KiB|MiB|GiB|TiB)$`)

const sizeTextMax = 32

// sizeShifts are the powers of two of the units.
var sizeShifts = map[string]uint{"B": 0, "KiB": 10, "MiB": 20, "GiB": 30, "TiB": 40}

var errSize = errors.New("want a size such as 1.5GiB, below 8 EiB")

// amountOf is a limit as a number, a size in bytes. A part of a byte is dropped, as the panel
// drops it.
func amountOf(l manifest.Limit) (int64, error) {
	if l.Size == "" {
		return l.N, nil
	}
	parts := sizeText.FindStringSubmatch(l.Size)
	if parts == nil || len(l.Size) > sizeTextMax {
		return 0, errSize
	}
	size, ok := new(big.Rat).SetString(parts[1])
	if !ok {
		return 0, errSize
	}
	size.Mul(size, new(big.Rat).SetInt(new(big.Int).Lsh(big.NewInt(1), sizeShifts[parts[2]])))
	bytes := new(big.Int).Quo(size.Num(), size.Denom())
	if !bytes.IsInt64() {
		return 0, errSize
	}
	return bytes.Int64(), nil
}
