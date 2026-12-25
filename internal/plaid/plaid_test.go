package plaid

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func TestCents(t *testing.T) {
	for in, want := range map[string]int64{"72.1": 7210, "0.29": 29, "-1.005": -101, "1.005": 101, "19.99": 1999, "4e2": 40000, "0": 0, "-500": -50000} {
		if got, err := Cents(json.Number(in)); err != nil || got != want {
			t.Errorf("Cents(%s) = %d %v, want %d", in, got, err, want)
		}
	}
	for _, in := range []string{"", "x", "1e40", "99999999999999999"} {
		if _, err := Cents(json.Number(in)); err == nil {
			t.Errorf("Cents(%q) accepted", in)
		}
	}
}

func TestSettings(t *testing.T) {
	key := strings.Repeat("ab", 32)
	if s := NewSettings("", "", "", ""); s.Enabled() || s.Problem != "" {
		t.Fatalf("empty = %+v", s)
	}
	if s := NewSettings("sandbox", "id", "hush", key); !s.Enabled() || s.BaseURL != "https://sandbox.plaid.com" {
		t.Fatalf("valid = %v", s.Problem)
	}
	for _, x := range [][4]string{{"sandbox", "id", "", key}, {"dev", "id", "hush", key}, {"sandbox", "id", "hush", "short"}} {
		if s := NewSettings(x[0], x[1], x[2], x[3]); s.Enabled() || s.Problem == "" || strings.Contains(s.Problem, "hush") {
			t.Fatalf("%v = %+v", x, s)
		}
	}
}

func TestSeal(t *testing.T) {
	s := NewSettings("sandbox", "id", "hush", strings.Repeat("ab", 32))
	a, err := s.Seal("access-1", "item-1")
	if err != nil || bytes.Contains(a, []byte("access-1")) {
		t.Fatalf("seal: %v", err)
	}
	if got, err := s.open(a, "item-1"); err != nil || got != "access-1" {
		t.Fatalf("open = %q %v", got, err)
	}
	if _, err := s.open(a, "item-2"); Code(err) != CodeKey {
		t.Fatalf("other item = %v", err)
	}
	other := NewSettings("sandbox", "id", "hush", strings.Repeat("cd", 32))
	if _, err := other.open(a, "item-1"); Code(err) != CodeKey {
		t.Fatalf("other key = %v", err)
	}
}
