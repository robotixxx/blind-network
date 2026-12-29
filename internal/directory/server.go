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
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// Server is the directory authority HTTP service.
type Server struct {
	priv      ed25519.PrivateKey
	statePath string

	mu        sync.RWMutex
	relays    map[string]RelayDescriptor // key: base64(ed25519 pub)
	relaySigs map[string][]byte
	services  map[string]*ServiceDescriptor
	logf      func(format string, args ...any)
}

type persistedState struct {
	Version  int                 `json:"version"`
	Relays   []SignedDescriptor  `json:"relays"`
	Services []ServiceDescriptor `json:"services"`
}

// NewServer creates a directory server with the given Ed25519 signing key.
func NewServer(priv ed25519.PrivateKey) *Server {
	return &Server{
		priv:      priv,
		relays:    make(map[string]RelayDescriptor),
		relaySigs: make(map[string][]byte),
		services:  make(map[string]*ServiceDescriptor),
		logf:      log.Printf,
	}
}

// NewPersistentServer loads saved records and persists each accepted update.
func NewPersistentServer(priv ed25519.PrivateKey, path string) (*Server, error) {
	if path == "" {
		return nil, errors.New("directory: state path is required")
	}
	s := NewServer(priv)
	s.statePath = path
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return nil, fmt.Errorf("directory: read state: %w", err)
	}
	if len(data) > 16<<20 {
		return nil, errors.New("directory: state file exceeds 16 MiB")
	}
	var state persistedState
	if err := json.Unmarshal(data, &state); err != nil {
		return nil, fmt.Errorf("directory: decode state: %w", err)
	}
	if state.Version != 1 {
		return nil, fmt.Errorf("directory: unsupported state version %d", state.Version)
	}
	for _, sd := range state.Relays {
		if err := sd.Verify(); err != nil {
			return nil, fmt.Errorf("directory: invalid saved relay: %w", err)
		}
		if _, _, err := net.SplitHostPort(sd.Descriptor.Address); err != nil {
			return nil, fmt.Errorf("directory: invalid saved relay address: %w", err)
		}
		key := base64.StdEncoding.EncodeToString(sd.Descriptor.Ed25519)
		s.relays[key] = sd.Descriptor
		s.relaySigs[key] = append([]byte(nil), sd.Signature...)
	}
	for i := range state.Services {
		d := state.Services[i]
		if err := d.Verify(); err != nil {
			return nil, fmt.Errorf("directory: invalid saved service descriptor: %w", err)
		}
		s.services[strings.ToLower(d.Address)] = &d
	}
	return s, nil
}

// persistLocked writes a full snapshot with an atomic rename. s.mu must be held.
func (s *Server) persistLocked() error {
	if s.statePath == "" {
		return nil
	}
	state := persistedState{Version: 1, Relays: make([]SignedDescriptor, 0, len(s.relays)), Services: make([]ServiceDescriptor, 0, len(s.services))}
	for key, d := range s.relays {
		state.Relays = append(state.Relays, SignedDescriptor{Descriptor: d, Signature: append([]byte(nil), s.relaySigs[key]...)})
	}
	for _, d := range s.services {
		state.Services = append(state.Services, *d)
	}
	sort.Slice(state.Relays, func(i, j int) bool { return state.Relays[i].Descriptor.Nickname < state.Relays[j].Descriptor.Nickname })
	sort.Slice(state.Services, func(i, j int) bool { return state.Services[i].Address < state.Services[j].Address })
	data, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return err
	}
	dir := filepath.Dir(s.statePath)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("directory: create state directory: %w", err)
	}
	f, err := os.CreateTemp(dir, ".bnw-directory-state-*")
	if err != nil {
		return fmt.Errorf("directory: create state file: %w", err)
	}
	name := f.Name()
	defer os.Remove(name)
	if err := f.Chmod(0o600); err != nil {
		_ = f.Close()
		return err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(name, s.statePath); err != nil {
		return fmt.Errorf("directory: replace state file: %w", err)
	}
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
	return nil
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
	key := base64.StdEncoding.EncodeToString(sd.Descriptor.Ed25519)

	s.mu.Lock()
	previous, existed := s.relays[key]
	previousSig := s.relaySigs[key]
	s.relays[key] = sd.Descriptor
	s.relaySigs[key] = append([]byte(nil), sd.Signature...)
	if err := s.persistLocked(); err != nil {
		if existed {
			s.relays[key] = previous
			s.relaySigs[key] = previousSig
		} else {
			delete(s.relays, key)
			delete(s.relaySigs, key)
		}
		s.mu.Unlock()
		http.Error(w, "could not save directory state", http.StatusInternalServerError)
		return
	}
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
