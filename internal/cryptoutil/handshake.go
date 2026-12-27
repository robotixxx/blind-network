// Package cryptoutil implements the B.N.W circuit handshake:
// X25519 Diffie-Hellman with HKDF-SHA256 session key derivation.
package cryptoutil

import (
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
)

const (
	KeySize  = 32
	AuthSize = 32
	hsInfo   = "bnw-hs-v1"
)

// GenerateX25519 creates a fresh ephemeral X25519 key pair.
func GenerateX25519() (*ecdh.PrivateKey, error) {
	return ecdh.X25519().GenerateKey(rand.Reader)
}

// SessionKeys is the result of a circuit handshake between an initiator
// and a relay.
type SessionKeys struct {
	Forward  []byte // initiator -> relay
	Backward []byte // relay -> initiator
	Auth     []byte // key confirmation value sent in CREATED
}

// DeriveSessionKeys computes the session keys from my private key, the peer's
// public key and whether I am the initiator of the handshake.
func DeriveSessionKeys(myPriv *ecdh.PrivateKey, peerPub []byte, initiator bool) (*SessionKeys, error) {
	if len(peerPub) != KeySize {
		return nil, errors.New("cryptoutil: bad peer public key length")
	}
	curve := ecdh.X25519()
	peer, err := curve.NewPublicKey(peerPub)
	if err != nil {
		return nil, err
	}
	shared, err := myPriv.ECDH(peer)
	if err != nil {
		return nil, err
	}
	myPub := myPriv.PublicKey().Bytes()

	var clientPub, relayPub []byte
	if initiator {
		clientPub, relayPub = myPub, peerPub
	} else {
		clientPub, relayPub = peerPub, myPub
	}

	salt := []byte(hsInfo)
	prk, err := hkdf.Extract(sha256.New, shared, salt)
	if err != nil {
		return nil, err
	}
	info := make([]byte, 0, len(hsInfo)+len(clientPub)+len(relayPub))
	info = append(info, hsInfo...)
	info = append(info, clientPub...)
	info = append(info, relayPub...)
	okm, err := hkdf.Expand(sha256.New, prk, string(info), 2*KeySize)
	if err != nil {
		return nil, err
	}

	fwd := append([]byte(nil), okm[:KeySize]...)
	back := append([]byte(nil), okm[KeySize:]...)

	h := sha256.New()
	h.Write([]byte("bnw-auth-v1"))
	h.Write(clientPub)
	h.Write(relayPub)
	h.Write(fwd)
	h.Write(back)
	auth := h.Sum(nil)

	return &SessionKeys{Forward: fwd, Backward: back, Auth: auth}, nil
}

// AuthEqual compares two authentication values in constant time.
func AuthEqual(a, b []byte) bool {
	return len(a) == len(b) && subtle.ConstantTimeCompare(a, b) == 1
}

// RelayAuthTranscript binds a relay's identity signature to both ephemeral
// handshake keys and the derived key confirmation value.
func RelayAuthTranscript(clientPub, relayPub, auth []byte) []byte {
	b := make([]byte, 0, len("bnw-relay-auth-v1")+len(clientPub)+len(relayPub)+len(auth))
	b = append(b, "bnw-relay-auth-v1"...)
	b = append(b, clientPub...)
	b = append(b, relayPub...)
	b = append(b, auth...)
	return b
}

// RendezvousAuthTranscript binds a hidden service's identity signature to
// the rendezvous cookie, both ephemeral keys and the derived key confirmation.
func RendezvousAuthTranscript(cookie, clientPub, servicePub, auth []byte) []byte {
	b := make([]byte, 0, len("bnw-rendezvous-auth-v1")+len(cookie)+len(clientPub)+len(servicePub)+len(auth))
	b = append(b, "bnw-rendezvous-auth-v1"...)
	b = append(b, cookie...)
	b = append(b, clientPub...)
	b = append(b, servicePub...)
	b = append(b, auth...)
	return b
}

const RelayHandshakePayloadSize = KeySize + AuthSize + ed25519.SignatureSize
