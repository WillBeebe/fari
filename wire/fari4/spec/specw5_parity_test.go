package spec

import (
	"math"
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/fari4/spec/internal/specw5"
)

func TestSpecW5DiagParityAndBoundaries(t *testing.T) {
	all := append([]DiagCode{ErrSyntax}, AllDiagCodes()...)
	if len(all) != 26 {
		t.Fatalf("expected 26 diag codes, got %d", len(all))
	}
	wantTiers := []int{0, 1, 1, 1, 1, 2, 2, 2, 3, 3, 3, 4, 4, 4, 5, 5, 5, 5, 6, 6, 6, 7, 7, 7, 8, 8}
	for i, c := range all {
		if got := DiagPrecedence(c); got != i {
			t.Fatalf("DiagPrecedence(%q) = %d, want %d", c, got, i)
		}
		if got := DiagTier(c); got != wantTiers[i] {
			t.Fatalf("DiagTier(%q) = %d, want %d", c, got, wantTiers[i])
		}
	}
	for _, bad := range []DiagCode{"", "F4-UNKNOWN", DiagCode(strings.Repeat("X", 64)), DiagCode("F4-\xff")} {
		if got := DiagPrecedence(bad); got != 999 {
			t.Fatalf("DiagPrecedence(%q) = %d, want 999", bad, got)
		}
		if got := DiagTier(bad); got != 999 {
			t.Fatalf("DiagTier(%q) = %d, want 999", bad, got)
		}
	}
	if _, err := specw5.TryDiagRank(strings.Repeat("A", 32)); err != nil {
		t.Fatalf("TryDiagRank at 32-byte cap failed: %v", err)
	}
	if _, err := specw5.TryDiagRank(strings.Repeat("A", 33)); err == nil {
		t.Fatal("TryDiagRank at cap+1 must fail explicitly")
	}
	if _, err := specw5.TryDiagRank("F4-\xff"); err == nil {
		t.Fatal("TryDiagRank on invalid UTF-8 must fail explicitly")
	}
}

func TestSpecW5CustodyParityAndBoundaries(t *testing.T) {
	names := CustodyTypeNames()
	if len(names) != 14 {
		t.Fatalf("CustodyTypeNames len = %d, want 14", len(names))
	}
	for i := 1; i < len(names); i++ {
		if names[i-1] >= names[i] {
			t.Fatalf("CustodyTypeNames not sorted: %v", names)
		}
	}
	// Mutating returned slice must not affect subsequent calls.
	names[0] = "MUTATED"
	if CustodyTypeNames()[0] == "MUTATED" {
		t.Fatal("CustodyTypeNames shared backing array")
	}

	wantSpecs := map[string]CustodyTypeSpec{
		"DealerSecret":      {Name: "DealerSecret", Lineage: 1, Scoped: true, Use: UseLinear, Secret: true},
		"ShareLease":        {Name: "ShareLease", Lineage: 2, Scoped: true, Use: UseLinear, Secret: true},
		"NextLeaseOrClosed": {Name: "NextLeaseOrClosed", Lineage: 3, Scoped: true, Use: UseLinear, Secret: true},
		"TallyKeyLease":     {Name: "TallyKeyLease", Lineage: 4, Scoped: true, Use: UseLinear, Secret: true},
		"Ciphertext":        {Name: "Ciphertext", Lineage: 5, Scoped: true, Use: UseReusable},
		"CustodySnapshot":   {Name: "CustodySnapshot", Lineage: 6, Scoped: true, Use: UseReusable},
		"ShareProof":        {Name: "ShareProof", Lineage: 7, Scoped: true, Use: UseReusable},
		"PlaintextTally":    {Name: "PlaintextTally", Lineage: 8, Scoped: true, Use: UseAffine, Secret: true},
		"VerifiedTally":     {Name: "VerifiedTally", Lineage: 9, Scoped: true, Use: UseAffine, Secret: true},
		"PublicBundle":      {Name: "PublicBundle", Lineage: 10, Scoped: true, Use: UseReusable, PublicProj: true},
		"PublishedTally":    {Name: "PublishedTally", Lineage: 11, Scoped: true, Use: UseReusable, PublicProj: true},
		"CleanReceipt":      {Name: "CleanReceipt", Lineage: 12, Scoped: false, Use: UseReusable, PublicProj: true},
		"CleanFailure":      {Name: "CleanFailure", Lineage: 13, Scoped: false, Use: UseReusable, PublicProj: true},
		"CustodyParams":     {Name: "CustodyParams", Lineage: 14, Scoped: false, Use: UseReusable, PublicProj: true},
	}
	for name, want := range wantSpecs {
		got, ok := LookupCustodyType(name)
		if !ok || got != want {
			t.Fatalf("LookupCustodyType(%q) = (%+v, %v), want (%+v, true)", name, got, ok, want)
		}
		nom, ok := CustodyNominalType(name, "scope1")
		if !ok || nom.Discipline() != want.Use {
			t.Fatalf("CustodyNominalType(%q) discipline mismatch", name)
		}
		if _, _, errMsg := ValidateCustodyNominal(nom); errMsg != "" {
			t.Fatalf("ValidateCustodyNominal(%q) unexpected error: %s", name, errMsg)
		}
		if IsCustodySecretType(nom) != want.Secret {
			t.Fatalf("IsCustodySecretType(%q) mismatch", name)
		}
	}
	for _, bad := range []string{"UnknownType", strings.Repeat("A", 64), "Bad\xffName"} {
		if _, ok := LookupCustodyType(bad); ok {
			t.Fatalf("LookupCustodyType(%q) unexpectedly succeeded", bad)
		}
		unknownNom := &TNominal{ID: NominalID{Module: CustodyIssuerModule, Name: bad}}
		if unknownNom.Discipline() != UseLinear || !IsCustodySecretType(unknownNom) {
			t.Fatalf("unknown custody nominal %q must fail closed", bad)
		}
		if _, _, msg := ValidateCustodyNominal(unknownNom); !strings.HasPrefix(msg, "unknown issuer custody type ") {
			t.Fatalf("unexpected ValidateCustodyNominal msg for %q: %q", bad, msg)
		}
	}
	if _, err := specw5.TryLookupCustodyType(strings.Repeat("B", 33)); err == nil {
		t.Fatal("TryLookupCustodyType at cap+1 must fail explicitly")
	}
}

func TestSpecW5DecodeMinimalUvarintParity(t *testing.T) {
	maxBytes := AppendMinimalUvarint(nil, math.MaxUint64)
	if len(maxBytes) != 10 {
		t.Fatalf("expected 10 bytes for MaxUint64, got %d", len(maxBytes))
	}
	// Longer trailing slice > 11 bytes with valid prefix must consume prefix cleanly.
	withTail := append([]byte{0x05}, make([]byte, 20)...)
	if v, n, err := DecodeMinimalUvarint(withTail); err != nil || v != 5 || n != 1 {
		t.Fatalf("withTail = (%d, %d, %v), want (5, 1, nil)", v, n, err)
	}
	if v, n, err := DecodeMinimalUvarint(maxBytes); err != nil || v != math.MaxUint64 || n != 10 {
		t.Fatalf("MaxUint64 = (%d, %d, %v)", v, n, err)
	}
	for _, tc := range []struct {
		src  []byte
		want string
	}{
		{nil, "truncated uvarint"},
		{[]byte{0x80}, "truncated uvarint"},
		{[]byte{0x81, 0x00}, "non-minimal uvarint encoding"},
		{[]byte{0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0x02}, "uvarint overflow"},
		{[]byte{0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0x80, 0x01}, "uvarint overflow"},
		{[]byte{0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0x01}, "uvarint overflow"},
	} {
		_, _, err := DecodeMinimalUvarint(tc.src)
		if err == nil || err.Error() != tc.want {
			t.Fatalf("DecodeMinimalUvarint(%x) err = %v, want %q", tc.src, err, tc.want)
		}
	}
}
