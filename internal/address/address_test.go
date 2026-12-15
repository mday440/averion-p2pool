package address

import (
	"encoding/hex"
	"testing"
)

func TestKeccakEmpty(t *testing.T) {
	h := Keccak256(nil)
	want := "c5d2460186f7233c927e7db2dcc703c0e500b653ca82273b7bfad8045d85a470"
	if hex.EncodeToString(h[:]) != want {
		t.Fatalf("keccak(empty) = %x", h)
	}
}

// Monero General Fund donation address (public).
const generalFund = "44AFFq5kSiGBoZ4NMDwYtN18obc8AemS33DBLWs3H7otXft3XjrpDtQGv7SqSsaBYBb98uNbr2VBBEt7f2wfn3RVGQBEP3A"

func TestValidPrimary(t *testing.T) {
	if err := Validate(generalFund); err != nil {
		t.Fatalf("expected valid, got %v", err)
	}
}

func TestTypoRejected(t *testing.T) {
	bad := generalFund[:50] + "x" + generalFund[51:]
	if err := Validate(bad); err == nil {
		t.Fatal("expected checksum error")
	}
}

func TestGarbageRejected(t *testing.T) {
	for _, s := range []string{"", "hello", "0OIl", generalFund[:94]} {
		if Validate(s) == nil {
			t.Fatalf("expected error for %q", s)
		}
	}
}
