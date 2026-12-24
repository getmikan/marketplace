package provider

import (
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"unicode/utf8"
)

// moneyExp is how many digits of an amount stand after the point. The panel counts in hundredths, and
// so do RUB, USD and EUR, all the adapters take.
const moneyExp = 2

// Money is an amount in hundredths of its currency.
type Money struct {
	Minor    int64
	Currency string
}

// wireMoney is Money as the items and their answers have it.
type wireMoney struct {
	Minor    int64  `json:"minor"`
	Currency string `json:"currency"`
	Exp      int    `json:"exp"`
}

func (m Money) wire() wireMoney { return wireMoney{m.Minor, m.Currency, moneyExp} }

// money is an amount somebody is to pay or to get back.
func (w wireMoney) money() (Money, error) {
	if w.Minor <= 0 || w.Currency == "" || w.Exp != moneyExp {
		return Money{}, errors.New("the amount is not a sum in hundredths of a currency")
	}
	return Money{w.Minor, w.Currency}, nil
}

// FormatMinor writes hundredths as the providers want them: 19900 is "199.00". The amount must not be
// negative.
func FormatMinor(minor int64) string { return fmt.Sprintf("%d.%02d", minor/100, minor%100) }

// ParseMinor reads a provider's amount: "199.00", "199.5" and "199" are 19900, 19950 and 19900. ok is
// false for anything but a sum with two digits after the point at most.
func ParseMinor(s string) (minor int64, ok bool) {
	whole, frac, dot := strings.Cut(s, ".")
	if !digits(whole) || dot && (len(frac) > moneyExp || !digits(frac)) {
		return 0, false
	}
	units, err := strconv.ParseInt(whole, 10, 64)
	if err != nil || units >= math.MaxInt64/100 {
		return 0, false
	}
	hundredths, _ := strconv.ParseInt(frac+strings.Repeat("0", moneyExp-len(frac)), 10, 64) // two digits
	return units*100 + hundredths, true
}

func digits(s string) bool { return s != "" && strings.Trim(s, "0123456789") == "" }

// Truncate cuts s to n characters, not bytes.
func Truncate(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n])
}
