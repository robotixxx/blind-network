package directory

import (
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"bnw/internal/bnwaddr"
)

// IntroPoint is one introduction point published by a hidden service.
type IntroPoint struct {
	Address string `json:"address"`  // intro relay host:port
	AuthKey []byte `json:"auth_key"` // 32-byte intro registration key
}

// ServiceDescriptor is a signed description of a .bnw hidden service.
// The signing key is the Ed25519 key embedded in Address.
type ServiceDescriptor struct {
	Address     string       `json:"address"`
	IntroKey    []byte       `json:"intro_key"` // X25519 public key for encrypting introduce requests
	IntroPoints []IntroPoint `json:"intro_points"`
	Published   int64        `json:"published"`
	Signature   []byte       `json:"signature,omitempty"`
}

func (d *ServiceDescriptor) signingBytes() ([]byte, error) {
	cp := *d
	cp.Signature = nil
	return json.Marshal(&cp)
}

// Sign fills Address from priv and signs the descriptor in place.
func (d *ServiceDescriptor) Sign(priv ed25519.PrivateKey) error {
	pub, ok := priv.Public().(ed25519.PublicKey)
	if !ok {
		return errors.New("directory: bad signing key")
	}
	addr, err := bnwaddr.FromPublicKey(pub)
	if err != nil {
		return err
	}
	d.Address = strings.ToLower(addr)
	b, err := d.signingBytes()
	if err != nil {
		return err
	}
	d.Signature = ed25519.Sign(priv, b)
	return nil
}

// Verify checks the descriptor signature against the public key embedded in
// its .bnw address, and validates intro point fields.
func (d *ServiceDescriptor) Verify() error {
	pub, err := bnwaddr.Parse(d.Address)
	if err != nil {
		return err
	}
	if len(d.Signature) != ed25519.SignatureSize {
		return errors.New("directory: missing service descriptor signature")
	}
	b, err := d.signingBytes()
	if err != nil {
		return err
	}
	if !ed25519.Verify(pub, b, d.Signature) {
		return errors.New("directory: bad service descriptor signature")
	}
	if len(d.IntroKey) != 32 {
		return errors.New("directory: service descriptor has bad intro key")
	}
	if len(d.IntroPoints) == 0 {
		return errors.New("directory: service descriptor has no intro points")
	}
	for _, ip := range d.IntroPoints {
		if ip.Address == "" || len(ip.AuthKey) != 32 {
			return fmt.Errorf("directory: malformed intro point in %s", d.Address)
		}
	}
	return nil
}

func (s *Server) handlePublishDescriptor(w http.ResponseWriter, r *http.Request) {
	var d ServiceDescriptor
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&d); err != nil {
		http.Error(w, "bad json: "+err.Error(), http.StatusBadRequest)
		return
	}
	if err := d.Verify(); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	key := strings.ToLower(d.Address)
	s.mu.Lock()
	previous, existed := s.services[key]
	s.services[key] = &d
	if err := s.persistLocked(); err != nil {
		if existed {
			s.services[key] = previous
		} else {
			delete(s.services, key)
		}
		s.mu.Unlock()
		http.Error(w, "could not save directory state", http.StatusInternalServerError)
		return
	}
	s.mu.Unlock()
	s.logf("published descriptor for %s (%d intro points)", key, len(d.IntroPoints))
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
}

func (s *Server) handleGetDescriptor(w http.ResponseWriter, r *http.Request) {
	addr := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("address")))
	if _, err := bnwaddr.Parse(addr); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	s.mu.RLock()
	d := s.services[addr]
	s.mu.RUnlock()
	if d == nil {
		http.Error(w, "descriptor not found", http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(d)
}

// PublishService verifies and uploads a signed service descriptor.
func (c *Client) PublishService(d *ServiceDescriptor) error {
	if err := d.Verify(); err != nil {
		return err
	}
	body, err := json.Marshal(d)
	if err != nil {
		return err
	}
	resp, err := c.HTTP.Post(c.BaseURL+"/descriptor", "application/json", bytesReader(body))
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("directory: publish descriptor failed: %s", resp.Status)
	}
	return nil
}

// FetchService downloads and verifies the descriptor for a .bnw address.
func (c *Client) FetchService(addr string) (*ServiceDescriptor, error) {
	resp, err := c.HTTP.Get(c.BaseURL + "/descriptor?address=" + url.QueryEscape(strings.ToLower(addr)))
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("directory: descriptor lookup for %s failed: %s", addr, resp.Status)
	}
	var d ServiceDescriptor
	if err := json.NewDecoder(resp.Body).Decode(&d); err != nil {
		return nil, err
	}
	if err := d.Verify(); err != nil {
		return nil, err
	}
	return &d, nil
}
