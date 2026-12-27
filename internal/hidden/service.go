// Package hidden implements B.N.W hidden services: self-authenticating
// ".bnw" addresses derived from Ed25519 keys, introduction points and
// rendezvous circuits.
package hidden

import (
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"strconv"
	"sync"
	"time"

	"bnw/internal/bnwaddr"
	"bnw/internal/client"
	"bnw/internal/cryptoutil"
	"bnw/internal/directory"
	"bnw/internal/protocol"
)

const introSigContext = "bnw-intro-v1"

// ServiceConfig configures a hidden service.
type ServiceConfig struct {
	Identity ed25519.PrivateKey
	Client   *client.Client
	Target   string            // local TCP address (host:port) that accepted streams are proxied to
	Ports    map[uint16]string // optional virtual service port -> local TCP target
	NumIntro int               // number of introduction points to publish (default 2)
	Logf     func(format string, args ...any)
}

type introRegistration struct {
	desc directory.IntroPoint
	circ *client.Circuit
}

// Service is a running hidden service.
type Service struct {
	cfg       ServiceConfig
	priv      ed25519.PrivateKey
	pub       ed25519.PublicKey
	introPriv *ecdh.PrivateKey
	address   string
	logf      func(format string, args ...any)

	mu     sync.Mutex
	intros []introRegistration
}

// deriveIntroKey deterministically derives the service's X25519 intro
// decryption key from its Ed25519 identity key.
func deriveIntroKey(priv ed25519.PrivateKey) (*ecdh.PrivateKey, error) {
	h := sha256.New()
	h.Write([]byte("bnw-intro-key-v1"))
	h.Write(priv.Seed())
	return ecdh.X25519().NewPrivateKey(h.Sum(nil))
}

// NewService validates the config and computes the .bnw address.
func NewService(cfg ServiceConfig) (*Service, error) {
	if len(cfg.Identity) != ed25519.PrivateKeySize {
		return nil, errors.New("hidden: ed25519 identity key required")
	}
	if cfg.Client == nil {
		return nil, errors.New("hidden: client required")
	}
	if _, _, err := net.SplitHostPort(cfg.Target); err != nil {
		return nil, fmt.Errorf("hidden: bad target address %q: %w", cfg.Target, err)
	}
	for virtual, target := range cfg.Ports {
		if virtual == 0 {
			return nil, errors.New("hidden: virtual service port must be between 1 and 65535")
		}
		if _, _, err := net.SplitHostPort(target); err != nil {
			return nil, fmt.Errorf("hidden: bad target for virtual port %d: %w", virtual, err)
		}
	}
	if cfg.NumIntro <= 0 {
		cfg.NumIntro = 2
	}
	logf := cfg.Logf
	if logf == nil {
		logf = log.Printf
	}
	pub := cfg.Identity.Public().(ed25519.PublicKey)
	addr, err := bnwaddr.FromPublicKey(pub)
	if err != nil {
		return nil, err
	}
	introPriv, err := deriveIntroKey(cfg.Identity)
	if err != nil {
		return nil, err
	}
	return &Service{
		cfg:       cfg,
		priv:      cfg.Identity,
		pub:       pub,
		introPriv: introPriv,
		address:   addr,
		logf:      logf,
	}, nil
}

// Address returns the service's "<base32>.bnw" address.
func (s *Service) Address() string { return s.address }

// randomSample returns k distinct random indexes in [0,n).
func randomSample(n, k int) ([]int, error) {
	if k > n {
		k = n
	}
	all := make([]int, n)
	for i := range all {
		all[i] = i
	}
	for i := 0; i < k; i++ {
		var b [4]byte
		if _, err := rand.Read(b[:]); err != nil {
			return nil, err
		}
		j := i + int(binary.BigEndian.Uint32(b[:]))%(n-i)
		all[i], all[j] = all[j], all[i]
	}
	return all[:k], nil
}

// Establish builds introduction circuits, registers them at the chosen
// introduction relays and publishes the signed descriptor to the directory.
func (s *Service) Establish() error {
	cons, err := s.cfg.Client.Consensus()
	if err != nil {
		return err
	}
	if len(cons.Relays) == 0 {
		return errors.New("hidden: no relays in consensus")
	}
	idx, err := randomSample(len(cons.Relays), s.cfg.NumIntro)
	if err != nil {
		return err
	}
	var established []introRegistration
	for _, i := range idx {
		relay := cons.Relays[i]
		circ, err := s.cfg.Client.BuildCircuitVia(cons, relay.Address)
		if err != nil {
			s.logf("[%s] intro circuit to %s failed: %v", s.address, relay.Address, err)
			continue
		}
		authKey := make([]byte, 32)
		if _, err := rand.Read(authKey); err != nil {
			circ.Close()
			continue
		}
		sig := ed25519.Sign(s.priv, append([]byte(introSigContext), authKey...))
		data := make([]byte, 0, 32+ed25519.PublicKeySize+ed25519.SignatureSize)
		data = append(data, authKey...)
		data = append(data, s.pub...)
		data = append(data, sig...)
		if err := circ.SendControl(protocol.RelayEstablishIntro, data); err != nil {
			circ.Close()
			continue
		}
		select {
		case m := <-circ.Control():
			if m.Command != protocol.RelayEstablishIntroAck {
				circ.Close()
				continue
			}
		case <-circ.Done():
			continue
		case <-time.After(10 * time.Second):
			circ.Close()
			continue
		}
		established = append(established, introRegistration{
			desc: directory.IntroPoint{Address: relay.Address, AuthKey: authKey},
			circ: circ,
		})
	}
	if len(established) == 0 {
		return errors.New("hidden: could not establish any introduction point")
	}
	s.mu.Lock()
	s.intros = established
	s.mu.Unlock()
	return s.Publish()
}

// Publish signs and uploads the current service descriptor.
func (s *Service) Publish() error {
	s.mu.Lock()
	intros := append([]introRegistration(nil), s.intros...)
	s.mu.Unlock()
	if len(intros) == 0 {
		return errors.New("hidden: service has no intro points")
	}
	ips := make([]directory.IntroPoint, len(intros))
	for i, ip := range intros {
		ips[i] = ip.desc
	}
	d := &directory.ServiceDescriptor{
		IntroKey:    s.introPriv.PublicKey().Bytes(),
		IntroPoints: ips,
		Published:   time.Now().Unix(),
	}
	if err := d.Sign(s.priv); err != nil {
		return err
	}
	return s.cfg.Client.PublishService(d)
}

// Serve handles introduce requests on the intro circuits and proxies the
// resulting rendezvous streams to cfg.Target. It blocks until stop is closed.
func (s *Service) Serve(stop <-chan struct{}) error {
	s.mu.Lock()
	intros := append([]introRegistration(nil), s.intros...)
	s.mu.Unlock()

	var wg sync.WaitGroup
	for _, ip := range intros {
		wg.Add(1)
		go func(ip introRegistration) {
			defer wg.Done()
			for {
				select {
				case <-stop:
					ip.circ.Close()
					return
				case <-ip.circ.Done():
					return
				case m := <-ip.circ.Control():
					if m.Command == protocol.RelayIntroduce2 {
						payload := append([]byte(nil), m.Data...)
						go s.handleIntroduce(payload)
					}
				}
			}
		}(ip)
	}
	wg.Wait()
	return nil
}

// openIntroRequest decrypts an introduce request encrypted to introPriv.
// Format: ephemeralPub(32) || AEAD(plaintext).
func (s *Service) openIntroRequest(enc []byte) ([]byte, error) {
	if len(enc) < cryptoutil.KeySize+protocol.AEADOverhead {
		return nil, errors.New("short introduce request")
	}
	ephPub := enc[:cryptoutil.KeySize]
	keys, err := cryptoutil.DeriveSessionKeys(s.introPriv, ephPub, false)
	if err != nil {
		return nil, err
	}
	layer, err := protocol.NewLayer(keys.Forward)
	if err != nil {
		return nil, err
	}
	return layer.Open(enc[cryptoutil.KeySize:])
}

func (s *Service) handleIntroduce(enc []byte) {
	plain, err := s.openIntroRequest(enc)
	if err != nil {
		s.logf("[%s] bad introduce request: %v", s.address, err)
		return
	}
	// plaintext: clientPub(32) || cookie(16) || rpAddrLen(2) || rpAddr
	if len(plain) < 32+16+2 {
		s.logf("[%s] malformed introduce payload", s.address)
		return
	}
	clientPub := plain[:32]
	cookie := plain[32:48]
	alen := int(binary.BigEndian.Uint16(plain[48:50]))
	if alen == 0 || len(plain) < 50+alen {
		s.logf("[%s] malformed introduce payload", s.address)
		return
	}
	rpAddr := string(plain[50 : 50+alen])

	privS, err := cryptoutil.GenerateX25519()
	if err != nil {
		return
	}
	keys, err := cryptoutil.DeriveSessionKeys(privS, clientPub, false)
	if err != nil {
		return
	}
	sealLayer, err := protocol.NewLayer(keys.Backward)
	if err != nil {
		return
	}
	openLayer, err := protocol.NewLayer(keys.Forward)
	if err != nil {
		return
	}

	circ, err := s.cfg.Client.BuildCircuitVia(nil, rpAddr)
	if err != nil {
		s.logf("[%s] rendezvous circuit via %s failed: %v", s.address, rpAddr, err)
		return
	}
	circ.SetDataLayers(sealLayer, openLayer)
	accept := circ.EnableAccept()

	serviceSig := ed25519.Sign(s.priv, cryptoutil.RendezvousAuthTranscript(cookie, clientPub, privS.PublicKey().Bytes(), keys.Auth))
	ctrl := make([]byte, 0, 16+cryptoutil.KeySize+cryptoutil.AuthSize+ed25519.SignatureSize)
	ctrl = append(ctrl, cookie...)
	ctrl = append(ctrl, privS.PublicKey().Bytes()...)
	ctrl = append(ctrl, keys.Auth...)
	ctrl = append(ctrl, serviceSig...)
	if err := circ.SendControl(protocol.RelayRendezvous1, ctrl); err != nil {
		circ.Close()
		s.logf("[%s] rendezvous setup failed: %v", s.address, err)
		return
	}
	s.logf("[%s] rendezvous established via %s", s.address, rpAddr)

	for {
		select {
		case st := <-accept:
			go s.proxy(st)
		case <-circ.Done():
			return
		}
	}
}

// proxy connects an accepted client stream to the local target service.
func (s *Service) proxy(st *client.Stream) {
	defer st.Close()
	target := s.cfg.Target
	if _, portText, err := net.SplitHostPort(st.Target()); err == nil {
		if port, err := strconv.ParseUint(portText, 10, 16); err == nil {
			if mapped := s.cfg.Ports[uint16(port)]; mapped != "" {
				target = mapped
			}
		}
	}
	conn, err := net.DialTimeout("tcp", target, 10*time.Second)
	if err != nil {
		s.logf("[%s] target %s unreachable: %v", s.address, target, err)
		return
	}
	defer conn.Close()

	done := make(chan struct{}, 2)
	go func() { _, _ = io.Copy(conn, st); done <- struct{}{} }()
	go func() { _, _ = io.Copy(st, conn); done <- struct{}{} }()
	<-done
	_ = conn.Close()
	_ = st.Close()
	<-done
}
