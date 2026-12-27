package directory

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"sort"
	"sync"
	"time"
)

// Server is the directory authority HTTP service.
type Server struct {
	priv ed25519.PrivateKey

	mu       sync.RWMutex
	relays   map[string]RelayDescriptor // key: base64(ed25519 pub)
	services map[string]*ServiceDescriptor
	logf     func(format string, args ...any)
}

// NewServer creates a directory server with the given Ed25519 signing key.
func NewServer(priv ed25519.PrivateKey) *Server {
	return &Server{
		priv:     priv,
		relays:   make(map[string]RelayDescriptor),
		services: make(map[string]*ServiceDescriptor),
		logf:     log.Printf,
	}
}

// Handler returns the HTTP routes of the directory.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /register", s.handleRegister)
	mux.HandleFunc("GET /consensus", s.handleConsensus)
	mux.HandleFunc("POST /descriptor", s.handlePublishDescriptor)
	mux.HandleFunc("GET /descriptor", s.handleGetDescriptor)
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("ok\n"))
	})
	return mux
}

func (s *Server) handleRegister(w http.ResponseWriter, r *http.Request) {
	var sd SignedDescriptor
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&sd); err != nil {
		http.Error(w, "bad json: "+err.Error(), http.StatusBadRequest)
		return
	}
	if err := sd.Verify(); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if _, _, err := net.SplitHostPort(sd.Descriptor.Address); err != nil {
		http.Error(w, "bad address: "+err.Error(), http.StatusBadRequest)
		return
	}
	if sd.Descriptor.Published == 0 {
		sd.Descriptor.Published = time.Now().Unix()
	}
	key := base64.StdEncoding.EncodeToString(sd.Descriptor.Ed25519)

	s.mu.Lock()
	_, existed := s.relays[key]
	s.relays[key] = sd.Descriptor
	s.mu.Unlock()

	if !existed {
		s.logf("registered relay %q at %s", sd.Descriptor.Nickname, sd.Descriptor.Address)
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
}

func (s *Server) handleConsensus(w http.ResponseWriter, r *http.Request) {
	s.mu.RLock()
	relays := make([]RelayDescriptor, 0, len(s.relays))
	for _, d := range s.relays {
		relays = append(relays, d)
	}
	s.mu.RUnlock()

	sort.Slice(relays, func(i, j int) bool {
		if relays[i].Nickname != relays[j].Nickname {
			return relays[i].Nickname < relays[j].Nickname
		}
		return relays[i].Address < relays[j].Address
	})

	c := &Consensus{Published: time.Now().Unix(), Relays: relays}
	if err := c.Sign(s.priv); err != nil {
		http.Error(w, "sign: "+err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(c)
}

// ListenAndServe starts the HTTP server.
func (s *Server) ListenAndServe(listen string) error {
	ln, err := net.Listen("tcp", listen)
	if err != nil {
		return err
	}
	s.logf("directory listening on %s", ln.Addr())
	srv := &http.Server{
		Handler:           s.Handler(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      15 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    16 << 10,
	}
	return srv.Serve(ln)
}

// RelayCount returns the number of registered relays (useful in tests).
func (s *Server) RelayCount() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.relays)
}

var errNoConsensus = errors.New("directory: no consensus")

// Client talks to a directory server.
type Client struct {
	BaseURL string
	DirPub  ed25519.PublicKey
	HTTP    *http.Client
}

// NewClient builds a directory client.
func NewClient(baseURL string, dirPub ed25519.PublicKey) *Client {
	return &Client{
		BaseURL: baseURL,
		DirPub:  dirPub,
		HTTP:    &http.Client{Timeout: 10 * time.Second},
	}
}

// Register signs and submits a relay descriptor.
func (c *Client) Register(d RelayDescriptor, priv ed25519.PrivateKey) error {
	d.Ed25519 = append([]byte(nil), priv.Public().(ed25519.PublicKey)...)
	if d.Published == 0 {
		d.Published = time.Now().Unix()
	}
	sig, err := SignDescriptor(d, priv)
	if err != nil {
		return err
	}
	body, err := json.Marshal(SignedDescriptor{Descriptor: d, Signature: sig})
	if err != nil {
		return err
	}
	resp, err := c.HTTP.Post(c.BaseURL+"/register", "application/json", bytesReader(body))
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("directory: register failed: %s", resp.Status)
	}
	return nil
}

// FetchConsensus downloads and verifies the signed consensus.
func (c *Client) FetchConsensus() (*Consensus, error) {
	resp, err := c.HTTP.Get(c.BaseURL + "/consensus")
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("directory: consensus failed: %s", resp.Status)
	}
	var cons Consensus
	if err := json.NewDecoder(resp.Body).Decode(&cons); err != nil {
		return nil, err
	}
	if err := cons.Verify(c.DirPub); err != nil {
		return nil, err
	}
	return &cons, nil
}
