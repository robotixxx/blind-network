package protocol

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"math"
	"sync"
)

const RekeyInterval uint64 = 1 << 20

// ErrDecrypt is returned when a cell fails authentication for a layer.
var ErrDecrypt = errors.New("protocol: layer decryption failed")

// Layer is one hop's symmetric key material in one direction.
// Each direction has its own counter-based nonce, starting at zero.
type Layer struct {
	key  [32]byte
	aead cipher.AEAD

	mu          sync.Mutex
	send        uint64
	recv        uint64
	sendExhaust bool
	recvExhaust bool
}

// NewLayer builds an AES-256-GCM layer from a 32-byte key.
func NewLayer(key []byte) (*Layer, error) {
	if len(key) != 32 {
		return nil, errors.New("protocol: layer key must be 32 bytes")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	l := &Layer{aead: aead}
	copy(l.key[:], key)
	return l, nil
}

func makeNonce(counter uint64) [12]byte {
	var n [12]byte
	binary.BigEndian.PutUint64(n[4:], counter)
	return n
}

func (l *Layer) aeadForEpoch(epoch uint64) (cipher.AEAD, error) {
	if epoch == 0 {
		return l.aead, nil
	}
	prk, err := hkdf.Extract(sha256.New, l.key[:], []byte("bnw-layer-rekey-v1"))
	if err != nil {
		return nil, err
	}
	var epochBytes [8]byte
	binary.BigEndian.PutUint64(epochBytes[:], epoch)
	info := append([]byte("bnw-layer-epoch-v1"), epochBytes[:]...)
	key, err := hkdf.Expand(sha256.New, prk, string(info), 32)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

// Seal encrypts plaintext with the next outgoing counter and returns the
// ciphertext (including the 16-byte tag).
func (l *Layer) Seal(plaintext []byte) []byte {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.sendExhaust {
		return nil
	}
	epoch := l.send / RekeyInterval
	nonce := makeNonce(l.send % RekeyInterval)
	aead, err := l.aeadForEpoch(epoch)
	if err != nil {
		return nil
	}
	sealed := aead.Seal(nil, nonce[:], plaintext, nil)
	if l.send == math.MaxUint64 {
		l.sendExhaust = true
	} else {
		l.send++
	}
	return sealed
}

// Open decrypts ciphertext with the next expected incoming counter.
// The counter only advances on success.
func (l *Layer) Open(ciphertext []byte) ([]byte, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.recvExhaust {
		return nil, ErrDecrypt
	}
	epoch := l.recv / RekeyInterval
	nonce := makeNonce(l.recv % RekeyInterval)
	aead, err := l.aeadForEpoch(epoch)
	if err != nil {
		return nil, ErrDecrypt
	}
	pt, err := aead.Open(nil, nonce[:], ciphertext, nil)
	if err != nil {
		return nil, ErrDecrypt
	}
	if l.recv == math.MaxUint64 {
		l.recvExhaust = true
	} else {
		l.recv++
	}
	return pt, nil
}

// SealForwardLayer wraps inner with the final flag and encrypts it under l.
// final=true means the recipient of this layer must process the relay message;
// final=false means it must forward the result to the next hop.
func SealForwardLayer(l *Layer, final bool, inner []byte) []byte {
	pt := make([]byte, 1+len(inner))
	if final {
		pt[0] = 1
	}
	copy(pt[1:], inner)
	return l.Seal(pt)
}

// OpenForwardLayer removes one layer and returns (final, inner, error).
// inner aliases the freshly decrypted buffer.
func OpenForwardLayer(l *Layer, payload []byte) (final bool, inner []byte, err error) {
	pt, err := l.Open(payload)
	if err != nil {
		return false, nil, err
	}
	if len(pt) < 1 || pt[0] > 1 {
		return false, nil, ErrDecrypt
	}
	return pt[0] == 1, pt[1:], nil
}
