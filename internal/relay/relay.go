// Package relay implements a B.N.W relay node: circuit creation, onion
// layer peeling, circuit extension and exit traffic (TCP streams).
package relay

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"sync"
	"time"

	"bnw/internal/client"
	"bnw/internal/cryptoutil"
	"bnw/internal/directory"
	"bnw/internal/protocol"
)

// Config holds the relay node configuration.
type Config struct {
	Nickname    string
	Listen      string // bind address, e.g. 127.0.0.1:7001
	Advertise   string // address to announce; defaults to the listener address
	DirURL      string
	DirPub      ed25519.PublicKey
	Identity    ed25519.PrivateKey
	TorProxy    string // optional local SOCKS5 proxy for relay-to-relay links
	DisableExit bool // reject ordinary RelayBegin requests while keeping rendezvous circuits usable
	Logf        func(format string, args ...any)
}

// Relay is a running B.N.W relay node.
type Relay struct {
	cfg  Config
	logf func(format string, args ...any)
	ln   net.Listener
	addr string

	regClient *directory.Client

	mu      sync.Mutex
	closed  bool
	counter uint64

	// Hidden service state.
	intros     map[[32]byte]*introEntry // authKey -> intro circuit
	rendezvous map[[16]byte]*circuit    // cookie -> client rendezvous circuit
}

type introEntry struct {
	circ       *circuit
	servicePub ed25519.PublicKey
}

// New creates a relay node (does not listen yet).
func New(cfg Config) (*Relay, error) {
	if cfg.Listen == "" {
		return nil, errors.New("relay: listen address required")
	}
	if len(cfg.Identity) != ed25519.PrivateKeySize {
		return nil, errors.New("relay: ed25519 identity key required")
	}
	if cfg.Nickname == "" {
		cfg.Nickname = "relay"
	}
	logf := cfg.Logf
	if logf == nil {
		logf = log.Printf
	}
	r := &Relay{
		cfg:        cfg,
		logf:       logf,
		intros:     make(map[[32]byte]*introEntry),
		rendezvous: make(map[[16]byte]*circuit),
	}
	if cfg.DirURL != "" {
		r.regClient = directory.NewClient(cfg.DirURL, cfg.DirPub)
	}
	return r, nil
}

// Listen binds the relay TCP socket and returns the actual listen address.
func (r *Relay) Listen() (string, error) {
	ln, err := net.Listen("tcp", r.cfg.Listen)
	if err != nil {
		return "", err
	}
	r.ln = ln
	r.addr = r.cfg.Advertise
	if r.addr == "" {
		r.addr = ln.Addr().String()
	}
	r.logf("[%s] listening on %s (advertised %s)", r.cfg.Nickname, ln.Addr(), r.addr)
	return ln.Addr().String(), nil
}

// Serve accepts incoming connections. It blocks until the listener is closed.
func (r *Relay) Serve() error {
	for {
		conn, err := r.ln.Accept()
		if err != nil {
			r.mu.Lock()
			closed := r.closed
			r.mu.Unlock()
			if closed {
				return nil
			}
			return err
		}
		cs := &connState{
			relay:    r,
			cc:       protocol.NewCellConn(conn),
			circuits: make(map[uint32]*circuit),
		}
		go r.handleConn(cs)
	}
}

// Close stops the relay.
func (r *Relay) Close() error {
	r.mu.Lock()
	r.closed = true
	r.mu.Unlock()
	if r.ln != nil {
		return r.ln.Close()
	}
	return nil
}

// RegisterOnce registers the relay with the directory.
func (r *Relay) RegisterOnce() error {
	if r.regClient == nil {
		return errors.New("relay: no directory configured")
	}
	d := directory.RelayDescriptor{
		Nickname:  r.cfg.Nickname,
		Address:   r.addr,
		Published: directory.NowUnix(),
	}
	return r.regClient.Register(d, r.cfg.Identity)
}

// RegisterLoop keeps the relay registered with the directory until stop is closed.
func (r *Relay) RegisterLoop(stop <-chan struct{}, interval time.Duration) {
	if r.regClient == nil {
		return
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		if err := r.RegisterOnce(); err != nil {
			r.logf("[%s] directory registration failed: %v", r.cfg.Nickname, err)
		}
		select {
		case <-stop:
			return
		case <-t.C:
		}
	}
}

func (r *Relay) nextConnID() uint64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.counter++
	return r.counter
}

// connState is the per-TCP-link state. Circuits are keyed by link-local circID.
type connState struct {
	relay *Relay
	cc    *protocol.CellConn

	mu       sync.Mutex
	circuits map[uint32]*circuit
	closed   bool
}

func (cs *connState) addCircuit(id uint32, c *circuit) {
	cs.mu.Lock()
	cs.circuits[id] = c
	cs.mu.Unlock()
}

func (cs *connState) getCircuit(id uint32) *circuit {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	return cs.circuits[id]
}

func (cs *connState) removeCircuit(id uint32, c *circuit) {
	cs.mu.Lock()
	if cur, ok := cs.circuits[id]; ok && cur == c {
		delete(cs.circuits, id)
	}
	cs.mu.Unlock()
}

func (cs *connState) close() {
	cs.mu.Lock()
	if cs.closed {
		cs.mu.Unlock()
		return
	}
	cs.closed = true
	cs.mu.Unlock()
	_ = cs.cc.Close()
}

// circuit is one hop's view of an onion circuit.
type circuit struct {
	relay *Relay
	in    *connState
	inID  uint32
	fwd   *protocol.Layer // decrypts cells coming from in
	back  *protocol.Layer // encrypts cells going to in

	// sendMu serialises wrapping + writing toward the previous hop so the
	// backward layer counter order always matches the wire order.
	sendMu sync.Mutex

	mu      sync.Mutex
	out     *connState
	outID   uint32
	streams map[uint16]*stream
	bridge  *circuit // rendezvous partner circuit (set at a rendezvous point)

	closeOnce sync.Once
}

type stream struct {
	id   uint16
	conn net.Conn
}

func (r *Relay) handleConn(cs *connState) {
	defer func() {
		cs.mu.Lock()
		circs := make([]*circuit, 0, len(cs.circuits))
		for _, c := range cs.circuits {
			circs = append(circs, c)
		}
		cs.mu.Unlock()
		for _, c := range circs {
			c.close()
		}
		cs.close()
	}()

	for {
		cell, err := cs.cc.ReadCell()
		if err != nil {
			return
		}
		switch cell.Command {
		case protocol.CmdCreate:
			r.handleCreate(cs, cell)
		case protocol.CmdRelay:
			r.handleRelay(cs, cell)
		case protocol.CmdDestroy:
			if c := cs.getCircuit(cell.CircID); c != nil {
				c.close()
			}
		default:
			// CREATED is consumed synchronously during circuit extension.
		}
	}
}

func (r *Relay) handleCreate(cs *connState, cell *protocol.Cell) {
	if len(cell.Payload) != cryptoutil.KeySize {
		return
	}
	if cs.getCircuit(cell.CircID) != nil {
		return
	}
	priv, err := cryptoutil.GenerateX25519()
	if err != nil {
		return
	}
	keys, err := cryptoutil.DeriveSessionKeys(priv, cell.Payload, false)
	if err != nil {
		return
	}
	fwd, err := protocol.NewLayer(keys.Forward)
	if err != nil {
		return
	}
	back, err := protocol.NewLayer(keys.Backward)
	if err != nil {
		return
	}
	c := &circuit{
		relay:   r,
		in:      cs,
		inID:    cell.CircID,
		fwd:     fwd,
		back:    back,
		streams: make(map[uint16]*stream),
	}
	cs.addCircuit(cell.CircID, c)

	pub := priv.PublicKey().Bytes()
	sig := ed25519.Sign(r.cfg.Identity, cryptoutil.RelayAuthTranscript(cell.Payload, pub, keys.Auth))
	payload := make([]byte, 0, cryptoutil.RelayHandshakePayloadSize)
	payload = append(payload, pub...)
	payload = append(payload, keys.Auth...)
	payload = append(payload, sig...)
	if err := cs.cc.WriteCell(&protocol.Cell{
		CircID:  cell.CircID,
		Command: protocol.CmdCreated,
		Payload: payload,
	}); err != nil {
		c.close()
	}
}

func (r *Relay) handleRelay(cs *connState, cell *protocol.Cell) {
	c := cs.getCircuit(cell.CircID)
	if c == nil {
		return
	}

	c.mu.Lock()
	isIn := c.in == cs && c.inID == cell.CircID
	c.mu.Unlock()

	if isIn {
		final, inner, err := protocol.OpenForwardLayer(c.fwd, cell.Payload)
		if err != nil {
			c.close()
			return
		}
		if !final {
			// Forward the still-encrypted inner payload to the next hop.
			out, outID := c.getOut()
			if out == nil {
				c.close()
				return
			}
			if err := out.cc.WriteCell(&protocol.Cell{
				CircID:  outID,
				Command: protocol.CmdRelay,
				Payload: inner,
			}); err != nil {
				c.close()
			}
			return
		}
		msg, err := protocol.DecodeRelayMsg(inner)
		if err != nil {
			c.close()
			return
		}
		// Bridged rendezvous circuits pass every end-to-end message to
		// their partner circuit.
		if br := c.getBridge(); br != nil {
			if err := br.sendBackward(msg); err != nil {
				c.close()
			}
			return
		}
		c.handleLocal(msg)
		return
	}

	// Cell arrived from the next hop: wrap it with our backward layer and
	// send it one step closer to the client.
	c.sendMu.Lock()
	wrapped := protocol.SealForwardLayer(c.back, false, cell.Payload)
	err := c.in.cc.WriteCell(&protocol.Cell{
		CircID:  c.inID,
		Command: protocol.CmdRelay,
		Payload: wrapped,
	})
	c.sendMu.Unlock()
	if err != nil {
		c.close()
	}
}

func (c *circuit) getOut() (*connState, uint32) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.out, c.outID
}

func (c *circuit) setOut(cs *connState, id uint32) {
	c.mu.Lock()
	c.out = cs
	c.outID = id
	c.mu.Unlock()
	cs.addCircuit(id, c)
}

// sendBackward sends a relay message addressed to the client (final layer).
func (c *circuit) sendBackward(m *protocol.RelayMsg) error {
	body, err := m.Encode()
	if err != nil {
		return err
	}
	c.sendMu.Lock()
	defer c.sendMu.Unlock()
	wrapped := protocol.SealForwardLayer(c.back, true, body)
	return c.in.cc.WriteCell(&protocol.Cell{
		CircID:  c.inID,
		Command: protocol.CmdRelay,
		Payload: wrapped,
	})
}

func (c *circuit) handleLocal(m *protocol.RelayMsg) {
	switch m.Command {
	case protocol.RelayExtend:
		if out, _ := c.getOut(); out != nil {
			return // only the last hop may be extended
		}
		if err := c.handleExtend(m.Data); err != nil {
			c.relay.logf("[%s] extend failed: %v", c.relay.cfg.Nickname, err)
			c.close()
		}
	case protocol.RelayBegin:
		if out, _ := c.getOut(); out != nil {
			return
		}
		if c.relay.cfg.DisableExit {
			_ = c.sendBackward(&protocol.RelayMsg{
				Command:  protocol.RelayEnd,
				StreamID: m.StreamID,
				Data:     []byte("exit traffic disabled"),
			})
			return
		}
		go c.handleBegin(m.StreamID, string(m.Data))
	case protocol.RelayData:
		if st := c.getStream(m.StreamID); st != nil {
			if _, err := st.conn.Write(m.Data); err != nil {
				c.closeStream(m.StreamID)
			}
		}
	case protocol.RelayEnd:
		c.closeStream(m.StreamID)

	// Hidden service (.bnw) messages.
	case protocol.RelayEstablishIntro:
		c.handleEstablishIntro(m.Data)
	case protocol.RelayIntroduce:
		c.handleIntroduce(m.Data)
	case protocol.RelayEstablishRendezvous:
		c.handleEstablishRendezvous(m.Data)
	case protocol.RelayRendezvous1:
		c.handleRendezvous1(m.Data)
	}
}

func (c *circuit) getBridge() *circuit {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.bridge
}

func (c *circuit) setBridge(br *circuit) {
	c.mu.Lock()
	c.bridge = br
	c.mu.Unlock()
}

// handleEstablishIntro registers c as an introduction circuit for authKey.
// data = authKey(32) || servicePub(32) || ed25519("bnw-intro-v1" || authKey).
func (c *circuit) handleEstablishIntro(data []byte) {
	const sigMsg = "bnw-intro-v1"
	if len(data) != 32+ed25519.PublicKeySize+ed25519.SignatureSize {
		return
	}
	authKey := data[:32]
	pub := ed25519.PublicKey(data[32 : 32+ed25519.PublicKeySize])
	sig := data[32+ed25519.PublicKeySize:]
	signed := append([]byte(sigMsg), authKey...)
	if !ed25519.Verify(pub, signed, sig) {
		return
	}
	var key [32]byte
	copy(key[:], authKey)

	r := c.relay
	r.mu.Lock()
	existing := r.intros[key]
	if existing == nil || existing.circ == c {
		r.intros[key] = &introEntry{circ: c, servicePub: pub}
	}
	r.mu.Unlock()
	if existing != nil && existing.circ != c {
		return // first registration wins
	}
	_ = c.sendBackward(&protocol.RelayMsg{Command: protocol.RelayEstablishIntroAck})
}

// handleIntroduce forwards an introduce request to the registered service.
// data = authKey(32) || introducePayload.
func (c *circuit) handleIntroduce(data []byte) {
	if len(data) <= 32 {
		return
	}
	var key [32]byte
	copy(key[:], data[:32])
	r := c.relay
	r.mu.Lock()
	entry := r.intros[key]
	r.mu.Unlock()
	if entry == nil {
		return
	}
	_ = entry.circ.sendBackward(&protocol.RelayMsg{
		Command:  protocol.RelayIntroduce2,
		StreamID: 0,
		Data:     data[32:],
	})
}

// handleEstablishRendezvous registers c under cookie for a future rendezvous.
func (c *circuit) handleEstablishRendezvous(data []byte) {
	if len(data) != 16 {
		return
	}
	var cookie [16]byte
	copy(cookie[:], data)
	r := c.relay
	r.mu.Lock()
	_, exists := r.rendezvous[cookie]
	if !exists {
		r.rendezvous[cookie] = c
	}
	r.mu.Unlock()
	if !exists {
		_ = c.sendBackward(&protocol.RelayMsg{Command: protocol.RelayEstablishRendezvousAck})
	}
}

// handleRendezvous1 links the service's circuit with the waiting client
// circuit and notifies the client. data = cookie(16) || handshakePayload.
func (c *circuit) handleRendezvous1(data []byte) {
	if len(data) < 16 {
		return
	}
	var cookie [16]byte
	copy(cookie[:], data[:16])
	rest := data[16:]

	r := c.relay
	r.mu.Lock()
	clientCirc := r.rendezvous[cookie]
	delete(r.rendezvous, cookie)
	r.mu.Unlock()
	if clientCirc == nil || clientCirc == c {
		return
	}
	c.setBridge(clientCirc)
	clientCirc.setBridge(c)
	if err := clientCirc.sendBackward(&protocol.RelayMsg{
		Command:  protocol.RelayRendezvous2,
		StreamID: 0,
		Data:     rest,
	}); err != nil {
		clientCirc.close()
		c.close()
	}
}

// handleExtend dials the next relay, performs a CREATE/CREATED handshake on
// behalf of the client and reports the CREATED payload back.
func (c *circuit) handleExtend(data []byte) error {
	if len(data) < 2+32 {
		return errors.New("extend: short payload")
	}
	alen := int(binary.BigEndian.Uint16(data[:2]))
	if len(data) < 2+alen+32 {
		return errors.New("extend: short payload")
	}
	addr := string(data[2 : 2+alen])
	peerPub := data[2+alen : 2+alen+32]

	next, nextID, createdPayload, err := c.relay.dialAndCreate(addr, peerPub)
	if err != nil {
		return err
	}
	c.setOut(next, nextID)
	go c.relay.handleConn(next)

	// Tell the client the extension succeeded.
	return c.sendBackward(&protocol.RelayMsg{
		Command:  protocol.RelayExtended,
		StreamID: 0,
		Data:     createdPayload,
	})
}

// dialAndCreate opens a dedicated TCP link to addr and sends CREATE.
// It reads CREATED synchronously before the link's read loop is started.
func (r *Relay) dialAndCreate(addr string, peerPub []byte) (*connState, uint32, []byte, error) {
	var conn net.Conn
	var err error
	if r.cfg.TorProxy != "" {
		conn, err = client.DialViaSOCKS5(context.Background(), r.cfg.TorProxy, addr)
	} else {
		conn, err = net.DialTimeout("tcp", addr, 5*time.Second)
	}
	if err != nil {
		return nil, 0, nil, fmt.Errorf("dial %s: %w", addr, err)
	}
	next := &connState{
		relay:    r,
		cc:       protocol.NewCellConn(conn),
		circuits: make(map[uint32]*circuit),
	}
	circID := randomCircID()
	if err := next.cc.WriteCell(&protocol.Cell{
		CircID:  circID,
		Command: protocol.CmdCreate,
		Payload: peerPub,
	}); err != nil {
		next.close()
		return nil, 0, nil, err
	}
	_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	reply, err := next.cc.ReadCell()
	_ = conn.SetReadDeadline(time.Time{})
	if err != nil {
		next.close()
		return nil, 0, nil, err
	}
	if reply.Command != protocol.CmdCreated || reply.CircID != circID || len(reply.Payload) != cryptoutil.RelayHandshakePayloadSize {
		next.close()
		return nil, 0, nil, errors.New("extend: bad CREATED reply")
	}
	return next, circID, reply.Payload, nil
}

func randomCircID() uint32 {
	var b [4]byte
	for {
		_, _ = rand.Read(b[:])
		id := binary.BigEndian.Uint32(b[:])
		if id != 0 {
			return id
		}
	}
}

func (c *circuit) handleBegin(streamID uint16, addr string) {
	if _, _, err := net.SplitHostPort(addr); err != nil {
		_ = c.sendBackward(&protocol.RelayMsg{Command: protocol.RelayEnd, StreamID: streamID, Data: []byte("bad address")})
		return
	}
	conn, err := net.DialTimeout("tcp", addr, 10*time.Second)
	if err != nil {
		_ = c.sendBackward(&protocol.RelayMsg{Command: protocol.RelayEnd, StreamID: streamID, Data: []byte("connect failed")})
		return
	}
	st := &stream{id: streamID, conn: conn}
	c.mu.Lock()
	if c.streams == nil {
		c.mu.Unlock()
		_ = conn.Close()
		return
	}
	if _, exists := c.streams[streamID]; exists {
		c.mu.Unlock()
		_ = conn.Close()
		return
	}
	c.streams[streamID] = st
	c.mu.Unlock()

	if err := c.sendBackward(&protocol.RelayMsg{Command: protocol.RelayConnected, StreamID: streamID}); err != nil {
		c.closeStream(streamID)
		return
	}

	// Read from the target socket and relay bytes back to the client.
	buf := make([]byte, protocol.RelayMaxData)
	for {
		n, err := conn.Read(buf)
		if n > 0 {
			data := append([]byte(nil), buf[:n]...)
			if sendErr := c.sendBackward(&protocol.RelayMsg{
				Command:  protocol.RelayData,
				StreamID: streamID,
				Data:     data,
			}); sendErr != nil {
				c.closeStream(streamID)
				return
			}
		}
		if err != nil {
			if !errors.Is(err, io.EOF) {
				// best-effort notification; connection is gone anyway
			}
			_ = c.sendBackward(&protocol.RelayMsg{Command: protocol.RelayEnd, StreamID: streamID})
			c.closeStream(streamID)
			return
		}
	}
}

func (c *circuit) getStream(id uint16) *stream {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.streams[id]
}

func (c *circuit) closeStream(id uint16) {
	c.mu.Lock()
	st := c.streams[id]
	delete(c.streams, id)
	c.mu.Unlock()
	if st != nil {
		_ = st.conn.Close()
	}
}

func (c *circuit) close() {
	c.closeOnce.Do(func() {
		c.mu.Lock()
		streams := c.streams
		c.streams = nil
		out := c.out
		outID := c.outID
		c.out = nil
		c.mu.Unlock()

		for _, st := range streams {
			_ = st.conn.Close()
		}
		c.in.removeCircuit(c.inID, c)
		if out != nil {
			out.removeCircuit(outID, c)
			_ = c.in.cc.WriteCell(&protocol.Cell{CircID: c.inID, Command: protocol.CmdDestroy})
			out.close()
		}
		c.relay.cleanupCircuit(c)
	})
}

// cleanupCircuit removes hidden-service registrations pointing at c and
// tears down a bridged partner circuit, if any.
func (r *Relay) cleanupCircuit(c *circuit) {
	r.mu.Lock()
	for k, e := range r.intros {
		if e.circ == c {
			delete(r.intros, k)
		}
	}
	for k, rc := range r.rendezvous {
		if rc == c {
			delete(r.rendezvous, k)
		}
	}
	r.mu.Unlock()

	c.mu.Lock()
	br := c.bridge
	c.bridge = nil
	c.mu.Unlock()
	if br != nil {
		br.mu.Lock()
		if br.bridge == c {
			br.bridge = nil
		}
		br.mu.Unlock()
		br.close()
	}
}
