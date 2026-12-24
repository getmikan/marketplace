package provider

import (
	"math"
	"testing"
)

func TestParseMinor(t *testing.T) {
	for s, want := range map[string]int64{"199.00": 19900, "199.5": 19950, "199": 19900, "0.01": 1, "0": 0} {
		if got, ok := ParseMinor(s); !ok || got != want {
			t.Errorf("ParseMinor(%q) = %d, %v", s, got, ok)
		}
	}
	for _, s := range []string{"", ".", "1.", ".5", "1.234", "-1", "+1", "1e3", "1,5", " 1", "1.-1", "92233720368547758", "99999999999999999999"} {
		if got, ok := ParseMinor(s); ok {
			t.Errorf("ParseMinor(%q) = %d, want none", s, got)
		}
	}
}

func TestFormatMinor(t *testing.T) {
	for minor, want := range map[int64]string{0: "0.00", 1: "0.01", 19900: "199.00", math.MaxInt64: "92233720368547758.07"} {
		if got := FormatMinor(minor); got != want {
			t.Errorf("FormatMinor(%d) = %s", minor, got)
		}
	}
}

func TestTruncate(t *testing.T) {
	if got := Truncate("Подписка", 4); got != "Подп" || Truncate("ok", 2) != "ok" {
		t.Errorf("Truncate gives %q", got)
	}
}
