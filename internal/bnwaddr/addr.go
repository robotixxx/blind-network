// Package bnwaddr implements self-authenticating .bnw addresses, derived
// from an Ed25519 service public key (similar to Tor v3 .onion addresses).
package bnwaddr

import (
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base32"
	"errors"
	"fmt"
	"strings"
)

const (
	// Suffix is the top-level domain of Blind Network services.
	Suffix = ".bnw"
	// Version is the address format version byte.
	Version byte = 1

	checksumLen = 2
	rawLen      = 1 + ed25519.PublicKeySize + checksumLen
	encodedLen  = 56 // ceil(rawLen*8/5)
)

var enc = base32.StdEncoding.WithPadding(base32.NoPadding)

func checksum(data []byte) []byte {
	h := sha256.New()
	h.Write([]byte("bnw-addr-v1"))
	h.Write(data)
	return h.Sum(nil)[:checksumLen]
}

// FromPublicKey encodes a service Ed25519 public key as "<base32>.bnw".
func FromPublicKey(pub ed25519.PublicKey) (string, error) {
	if len(pub) != ed25519.PublicKeySize {
		return "", errors.New("bnwaddr: bad public key length")
	}
	raw := make([]byte, rawLen)
	raw[0] = Version
	copy(raw[1:1+ed25519.PublicKeySize], pub)
	copy(raw[1+ed25519.PublicKeySize:], checksum(raw[:1+ed25519.PublicKeySize]))
	return strings.ToLower(enc.EncodeToString(raw)) + Suffix, nil
}

// Parse validates a .bnw address and returns the embedded Ed25519 public key.
func Parse(addr string) (ed25519.PublicKey, error) {
	a := strings.ToLower(strings.TrimSpace(addr))
	if !strings.HasSuffix(a, Suffix) {
		return nil, fmt.Errorf("bnwaddr: address must end with %s", Suffix)
	}
	body := strings.TrimSuffix(a, Suffix)
	if len(body) != encodedLen {
		return nil, errors.New("bnwaddr: bad address length")
	}
	raw, err := enc.DecodeString(strings.ToUpper(body))
	if err != nil {
		return nil, fmt.Errorf("bnwaddr: bad base32: %w", err)
	}
	if len(raw) != rawLen {
		return nil, errors.New("bnwaddr: bad address length")
	}
	if raw[0] != Version {
		return nil, fmt.Errorf("bnwaddr: unsupported version %d", raw[0])
	}
	want := checksum(raw[:1+ed25519.PublicKeySize])
	if subtle.ConstantTimeCompare(want, raw[1+ed25519.PublicKeySize:]) != 1 {
		return nil, errors.New("bnwaddr: checksum mismatch")
	}
	pub := make(ed25519.PublicKey, ed25519.PublicKeySize)
	copy(pub, raw[1:1+ed25519.PublicKeySize])
	return pub, nil
}

// IsAddress reports whether s looks like a .bnw address (syntactically).
func IsAddress(s string) bool {
	return strings.HasSuffix(strings.ToLower(strings.TrimSpace(s)), Suffix)
}
