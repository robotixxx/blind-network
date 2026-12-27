package bnwaddr

import (
	"crypto/ed25519"
	"crypto/rand"
	"strings"
	"testing"
)

func TestAddressRoundTrip(t *testing.T) {
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	addr, err := FromPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	if len(addr) != encodedLen+len(Suffix) || !strings.HasSuffix(addr, ".bnw") {
		t.Fatalf("unexpected address format: %q", addr)
	}
	got, err := Parse(addr)
	if err != nil {
		t.Fatal(err)
	}
	if !pub.Equal(got) {
		t.Fatal("parsed key differs from original")
	}

	// Flip one character in the body: must fail checksum or decode.
	bad := []byte(addr)
	if bad[10] == 'a' {
		bad[10] = 'b'
	} else {
		bad[10] = 'a'
	}
	if _, err := Parse(string(bad)); err == nil {
		t.Fatal("expected corrupted address to be rejected")
	}
	if _, err := Parse("example.com"); err == nil {
		t.Fatal("expected non-.bnw address to be rejected")
	}
}
