package hidden

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"bnw/internal/bnwaddr"
	"bnw/internal/client"
	"bnw/internal/cryptoutil"
	"bnw/internal/protocol"
)

// Dialer establishes end-to-end sessions to .bnw hidden services.
type Dialer struct {
	Client  *client.Client
	Timeout time.Duration // rendezvous timeout (default 25s)
	Logf    func(format string, args ...any)
}

// Session is a live end-to-end connection to a hidden service, carried by a
// rendezvous circuit whose far end is bridged to the service's circuit.
type Session struct {
	addr string
	circ *client.Circuit
}

// Address returns the .bnw address of the service.
func (s *Session) Address() string { return s.addr }

// Path returns the rendezvous circuit path.
func (s *Session) Path() string { return s.circ.Path() }

// OpenStream opens a stream to the hidden service.
func (s *Session) OpenStream() (*client.Stream, error) { return s.OpenStreamPort(80) }

// OpenStreamPort opens the requested virtual service port.
func (s *Session) OpenStreamPort(port uint16) (*client.Stream, error) {
	return s.circ.OpenStream(net.JoinHostPort(s.addr, fmt.Sprint(port)))
}

// Close tears down the session and its rendezvous circuit.
func (s *Session) Close() error { return s.circ.Close() }

// HTTPClient returns an *http.Client that sends every connection to the
// hidden service over this session.
func (s *Session) HTTPClient(timeout time.Duration) *http.Client {
	if timeout <= 0 {
		timeout = 60 * time.Second
	}
	tr := &http.Transport{
		Proxy:             nil,
		DisableKeepAlives: true,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			_, port, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, err
			}
			p, err := strconv.Atoi(port)
			if err != nil {
				return nil, err
			}
			return s.OpenStreamPort(uint16(p))
		},
	}
	return &http.Client{Transport: tr, Timeout: timeout}
}

func (d *Dialer) logf(format string, args ...any) {
	if d.Logf != nil {
		d.Logf(format, args...)
	} else {
		log.Printf(format, args...)
	}
}

// sealIntroPayload encrypts plaintext to the service's X25519 intro key.
func sealIntroPayload(introKey, plaintext []byte) ([]byte, error) {
	eph, err := cryptoutil.GenerateX25519()
	if err != nil {
		return nil, err
	}
	keys, err := cryptoutil.DeriveSessionKeys(eph, introKey, true)
	if err != nil {
		return nil, err
	}
	layer, err := protocol.NewLayer(keys.Forward)
	if err != nil {
		return nil, err
	}
	sealed := layer.Seal(plaintext)
	out := make([]byte, 0, cryptoutil.KeySize+len(sealed))
	out = append(out, eph.PublicKey().Bytes()...)
	return append(out, sealed...), nil
}

// Dial performs the full hidden service rendezvous for addr:
//  1. fetch + verify the service descriptor,
//  2. build a circuit to a random rendezvous point and register a cookie,
//  3. build a circuit to an introduction point and send an encrypted
//     introduce request,
//  4. wait for RENDEZVOUS2 and derive the end-to-end session keys.
func (d *Dialer) Dial(addr string) (*Session, error) {
	if d.Client == nil {
		return nil, errors.New("hidden: client required")
	}
	addr = strings.ToLower(strings.TrimSpace(addr))
	if _, err := bnwaddr.Parse(addr); err != nil {
		return nil, err
	}
	desc, err := d.Client.FetchService(addr)
	if err != nil {
		return nil, err
	}
	if !strings.EqualFold(desc.Address, addr) {
		return nil, errors.New("hidden: descriptor address mismatch")
	}
	cons, err := d.Client.Consensus()
	if err != nil {
		return nil, err
	}
	if len(cons.Relays) == 0 {
		return nil, errors.New("hidden: no relays in consensus")
	}

	// 1) Rendezvous circuit + cookie.
	var rpIdx [4]byte
	if _, err := rand.Read(rpIdx[:]); err != nil {
		return nil, err
	}
	rp := cons.Relays[binary.BigEndian.Uint32(rpIdx[:])%uint32(len(cons.Relays))]
	circRP, err := d.Client.BuildCircuitVia(cons, rp.Address)
	if err != nil {
		return nil, err
	}
	cookie := make([]byte, 16)
	if _, err := rand.Read(cookie); err != nil {
		circRP.Close()
		return nil, err
	}
	if err := circRP.SendControl(protocol.RelayEstablishRendezvous, cookie); err != nil {
		circRP.Close()
		return nil, err
	}

	// 2) Build the encrypted introduce payload for the service.
	privC, err := cryptoutil.GenerateX25519()
	if err != nil {
		circRP.Close()
		return nil, err
	}
	plain := make([]byte, 0, 32+16+2+len(rp.Address))
	plain = append(plain, privC.PublicKey().Bytes()...)
	plain = append(plain, cookie...)
	var l [2]byte
	binary.BigEndian.PutUint16(l[:], uint16(len(rp.Address)))
	plain = append(plain, l[:]...)
	plain = append(plain, rp.Address...)
	introEnc, err := sealIntroPayload(desc.IntroKey, plain)
	if err != nil {
		circRP.Close()
		return nil, err
	}

	// 3) Send the introduce request through an introduction point.
	var introCirc *client.Circuit
	var lastErr error
	for _, ip := range desc.IntroPoints {
		ci, err := d.Client.BuildCircuitVia(cons, ip.Address)
		if err != nil {
			lastErr = err
			continue
		}
		data := make([]byte, 0, len(ip.AuthKey)+len(introEnc))
		data = append(data, ip.AuthKey...)
		data = append(data, introEnc...)
		if err := ci.SendControl(protocol.RelayIntroduce, data); err != nil {
			ci.Close()
			lastErr = err
			continue
		}
		introCirc = ci
		break
	}
	if introCirc == nil {
		circRP.Close()
		if lastErr == nil {
			lastErr = errors.New("no introduction point reachable")
		}
		return nil, fmt.Errorf("hidden: introduce failed: %w", lastErr)
	}
	defer introCirc.Close()

	// 4) Wait for RENDEZVOUS2 on the rendezvous circuit.
	timeout := d.Timeout
	if timeout <= 0 {
		timeout = 25 * time.Second
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	var rv2 *protocol.RelayMsg
	for rv2 == nil {
		select {
		case m := <-circRP.Control():
			if m.Command == protocol.RelayRendezvous2 {
				rv2 = m
			}
		case <-circRP.Done():
			return nil, errors.New("hidden: rendezvous circuit closed before rendezvous")
		case <-timer.C:
			circRP.Close()
			return nil, errors.New("hidden: rendezvous timeout")
		}
	}
	if len(rv2.Data) != cryptoutil.KeySize+cryptoutil.AuthSize+ed25519.SignatureSize {
		circRP.Close()
		return nil, errors.New("hidden: malformed RENDEZVOUS2")
	}
	serviceEph := rv2.Data[:cryptoutil.KeySize]
	auth := rv2.Data[cryptoutil.KeySize : cryptoutil.KeySize+cryptoutil.AuthSize]
	signature := rv2.Data[cryptoutil.KeySize+cryptoutil.AuthSize:]
	identityPub, err := bnwaddr.Parse(addr)
	if err != nil {
		circRP.Close()
		return nil, err
	}
	transcript := cryptoutil.RendezvousAuthTranscript(cookie, privC.PublicKey().Bytes(), serviceEph, auth)
	if !ed25519.Verify(identityPub, transcript, signature) {
		circRP.Close()
		return nil, errors.New("hidden: service identity signature failed")
	}
	keys, err := cryptoutil.DeriveSessionKeys(privC, serviceEph, true)
	if err != nil {
		circRP.Close()
		return nil, err
	}
	if !cryptoutil.AuthEqual(keys.Auth, auth) {
		circRP.Close()
		return nil, errors.New("hidden: rendezvous authentication failed")
	}
	sealLayer, err := protocol.NewLayer(keys.Forward)
	if err != nil {
		circRP.Close()
		return nil, err
	}
	openLayer, err := protocol.NewLayer(keys.Backward)
	if err != nil {
		circRP.Close()
		return nil, err
	}
	circRP.SetDataLayers(sealLayer, openLayer)
	return &Session{addr: addr, circ: circRP}, nil
}
