// Package directory implements the B.N.W directory authority: relays
// register signed descriptors and clients fetch a signed consensus.
package directory

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// RelayDescriptor describes one relay available to build circuits through.
type RelayDescriptor struct {
	Nickname  string `json:"nickname"`
	Address   string `json:"address"` // host:port, reachable by other nodes
	Ed25519   []byte `json:"ed25519"` // relay signing public key (identity)
	Published int64  `json:"published"`
}

// SignedDescriptor is a relay descriptor plus its Ed25519 signature.
type SignedDescriptor struct {
	Descriptor RelayDescriptor `json:"descriptor"`
	Signature  []byte          `json:"signature"`
}

// Consensus is the signed list of relays published by the directory.
type Consensus struct {
	Published int64             `json:"published"`
	Relays    []RelayDescriptor `json:"relays"`
	Signature []byte            `json:"signature,omitempty"`
}

func descriptorBytes(d RelayDescriptor) ([]byte, error) { return json.Marshal(d) }

// SignDescriptor signs d with the relay's Ed25519 identity key.
func SignDescriptor(d RelayDescriptor, priv ed25519.PrivateKey) ([]byte, error) {
	b, err := descriptorBytes(d)
	if err != nil {
		return nil, err
	}
	return ed25519.Sign(priv, b), nil
}

// Verify checks the signature of a SignedDescriptor against its embedded key.
func (sd *SignedDescriptor) Verify() error {
	if len(sd.Descriptor.Ed25519) != ed25519.PublicKeySize {
		return errors.New("directory: bad relay ed25519 key")
	}
	b, err := descriptorBytes(sd.Descriptor)
	if err != nil {
		return err
	}
	if !ed25519.Verify(ed25519.PublicKey(sd.Descriptor.Ed25519), b, sd.Signature) {
		return errors.New("directory: bad relay descriptor signature")
	}
	if sd.Descriptor.Nickname == "" || sd.Descriptor.Address == "" {
		return errors.New("directory: relay descriptor missing fields")
	}
	return nil
}

// SignConsensus signs the consensus in place with the directory key.
func (c *Consensus) Sign(priv ed25519.PrivateKey) error {
	if c.Relays == nil {
		c.Relays = []RelayDescriptor{}
	}
	c.Signature = nil
	b, err := json.Marshal(c)
	if err != nil {
		return err
	}
	c.Signature = ed25519.Sign(priv, b)
	return nil
}

// VerifyConsensus checks the directory signature on c.
func (c *Consensus) Verify(pub ed25519.PublicKey) error {
	if len(pub) != ed25519.PublicKeySize {
		return errors.New("directory: bad directory public key")
	}
	if len(c.Signature) != ed25519.SignatureSize {
		return errors.New("directory: missing consensus signature")
	}
	cp := Consensus{Published: c.Published, Relays: c.Relays}
	b, err := json.Marshal(&cp)
	if err != nil {
		return err
	}
	if !ed25519.Verify(pub, b, c.Signature) {
		return errors.New("directory: bad consensus signature")
	}
	for _, r := range c.Relays {
		if len(r.Ed25519) != ed25519.PublicKeySize || r.Address == "" {
			return fmt.Errorf("directory: malformed relay in consensus: %q", r.Nickname)
		}
	}
	return nil
}

// LoadOrCreateKey loads an Ed25519 private key from path or creates a new one
// (and writes its public key to path+".pub").
func LoadOrCreateKey(path string) (ed25519.PrivateKey, error) {
	if data, err := os.ReadFile(path); err == nil {
		if len(data) != ed25519.PrivateKeySize {
			return nil, fmt.Errorf("directory: bad key file %s", path)
		}
		priv := ed25519.PrivateKey(data)
		pub := priv.Public().(ed25519.PublicKey)
		if err := os.WriteFile(path+".pub", pub, 0o644); err != nil {
			return nil, err
		}
		return priv, nil
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	if err := os.WriteFile(path, priv, 0o600); err != nil {
		return nil, err
	}
	if err := os.WriteFile(path+".pub", pub, 0o644); err != nil {
		return nil, err
	}
	return priv, nil
}

// LoadPubKey reads a raw 32-byte Ed25519 public key file.
func LoadPubKey(path string) (ed25519.PublicKey, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if len(data) != ed25519.PublicKeySize {
		return nil, fmt.Errorf("directory: bad public key file %s", path)
	}
	return ed25519.PublicKey(data), nil
}

// NowUnix is a small helper for descriptor timestamps.
func NowUnix() int64 { return time.Now().Unix() }
