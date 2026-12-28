package client

import (
	"context"
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"time"

	"bnw/internal/cryptoutil"
	"bnw/internal/directory"
	"bnw/internal/protocol"
)

// Circuit is an established onion circuit through 1..3 relays.
type Circuit struct {
	conn   *protocol.CellConn
	circID uint32

	relays []directory.RelayDescriptor
	fwd    []*protocol.Layer // client -> hop (Seal)
	back   []*protocol.Layer // hop -> client (Open)

	// sendMu serialises wrapping + writing so that the order in which
	// layer counters are consumed always matches the order on the wire.
	sendMu   sync.Mutex
	dataSeal *protocol.Layer // optional end-to-end encryption for DATA payloads

	mu         sync.Mutex
	streams    map[uint16]*Stream
	nextStream uint16
	closed     bool
	acceptCh   chan *Stream            // non-nil when accepting remote-initiated streams
	dataOpen   *protocol.Layer         // optional end-to-end decryption for DATA payloads
	ctrlCh     chan *protocol.RelayMsg // control messages with StreamID 0
	done       chan struct{}
	closeOnce  sync.Once
}

func pickHops(relays []directory.RelayDescriptor, n int) ([]directory.RelayDescriptor, error) {
	if len(relays) < n {
		return nil, fmt.Errorf("client: need %d relays, consensus has %d", n, len(relays))
	}
	idx := make([]int, len(relays))
	for i := range idx {
		idx[i] = i
	}
	// Fisher-Yates with crypto randomness, take first n.
	for i := 0; i < n; i++ {
		var b [4]byte
		if _, err := rand.Read(b[:]); err != nil {
			return nil, err
		}
		j := i + int(binary.BigEndian.Uint32(b[:]))%(len(idx)-i)
		idx[i], idx[j] = idx[j], idx[i]
	}
	out := make([]directory.RelayDescriptor, n)
	for i := 0; i < n; i++ {
		out[i] = relays[idx[i]]
	}
	return out, nil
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

func newCircuit(hops []directory.RelayDescriptor, torProxy string) (*Circuit, error) {
	var conn net.Conn
	var err error
	if torProxy != "" {
		conn, err = DialViaSOCKS5(context.Background(), torProxy, hops[0].Address)
	} else {
		conn, err = net.DialTimeout("tcp", hops[0].Address, 10*time.Second)
	}
	if err != nil {
		return nil, fmt.Errorf("client: dial guard %s: %w", hops[0].Address, err)
	}
	c := &Circuit{
		conn:    protocol.NewCellConn(conn),
		circID:  randomCircID(),
		streams: make(map[uint16]*Stream),
		ctrlCh:  make(chan *protocol.RelayMsg, 16),
		done:    make(chan struct{}),
	}

	// First hop: CREATE / CREATED handshake.
	priv, err := cryptoutil.GenerateX25519()
	if err != nil {
		conn.Close()
		return nil, err
	}
	if err := c.conn.WriteCell(&protocol.Cell{
		CircID:  c.circID,
		Command: protocol.CmdCreate,
		Payload: priv.PublicKey().Bytes(),
	}); err != nil {
		conn.Close()
		return nil, err
	}
	_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	reply, err := c.conn.ReadCell()
	_ = conn.SetReadDeadline(time.Time{})
	if err != nil {
		conn.Close()
		return nil, fmt.Errorf("client: CREATE handshake failed: %w", err)
	}
	if reply.Command != protocol.CmdCreated || reply.CircID != c.circID ||
		len(reply.Payload) != cryptoutil.RelayHandshakePayloadSize {
		conn.Close()
		return nil, errors.New("client: bad CREATED reply")
	}
	if err := c.addHop(hops[0], priv,
		reply.Payload[:cryptoutil.KeySize],
		reply.Payload[cryptoutil.KeySize:cryptoutil.KeySize+cryptoutil.AuthSize],
		reply.Payload[cryptoutil.KeySize+cryptoutil.AuthSize:]); err != nil {
		conn.Close()
		return nil, err
	}

	// Remaining hops: EXTEND through the current circuit end.
	for i := 1; i < len(hops); i++ {
		if err := c.extend(hops[i]); err != nil {
			_ = conn.Close()
			return nil, err
		}
	}

	go c.readLoop()
	return c, nil
}

func (c *Circuit) addHop(rd directory.RelayDescriptor, priv *ecdh.PrivateKey, relayPub, auth, signature []byte) error {
	if len(rd.Ed25519) != ed25519.PublicKeySize || len(signature) != ed25519.SignatureSize {
		return errors.New("client: relay identity signature missing")
	}
	transcript := cryptoutil.RelayAuthTranscript(priv.PublicKey().Bytes(), relayPub, auth)
	if !ed25519.Verify(ed25519.PublicKey(rd.Ed25519), transcript, signature) {
		return fmt.Errorf("client: relay identity verification failed for %s", rd.Nickname)
	}
	keys, err := cryptoutil.DeriveSessionKeys(priv, relayPub, true)
	if err != nil {
		return err
	}
	if !cryptoutil.AuthEqual(keys.Auth, auth) {
		return errors.New("client: handshake authentication failed")
	}
	fwd, err := protocol.NewLayer(keys.Forward)
	if err != nil {
		return err
	}
	back, err := protocol.NewLayer(keys.Backward)
	if err != nil {
		return err
	}
	c.fwd = append(c.fwd, fwd)
	c.back = append(c.back, back)
	c.relays = append(c.relays, rd)
	return nil
}

func (c *Circuit) extend(rd directory.RelayDescriptor) error {
	priv, err := cryptoutil.GenerateX25519()
	if err != nil {
		return err
	}
	addr := []byte(rd.Address)
	data := make([]byte, 2+len(addr)+cryptoutil.KeySize)
	binary.BigEndian.PutUint16(data[:2], uint16(len(addr)))
	copy(data[2:], addr)
	copy(data[2+len(addr):], priv.PublicKey().Bytes())

	target := len(c.fwd) - 1
	if err := c.sendRelay(target, &protocol.RelayMsg{Command: protocol.RelayExtend, Data: data}); err != nil {
		return err
	}
	hop, msg, err := c.readBackward()
	if err != nil {
		return fmt.Errorf("client: extend to %s: %w", rd.Address, err)
	}
	if hop != target || msg.Command != protocol.RelayExtended {
		return fmt.Errorf("client: unexpected reply to EXTEND (hop %d, cmd %d)", hop, msg.Command)
	}
	if len(msg.Data) != cryptoutil.RelayHandshakePayloadSize {
		return errors.New("client: bad EXTENDED payload")
	}
	return c.addHop(rd, priv,
		msg.Data[:cryptoutil.KeySize],
		msg.Data[cryptoutil.KeySize:cryptoutil.KeySize+cryptoutil.AuthSize],
		msg.Data[cryptoutil.KeySize+cryptoutil.AuthSize:])
}

// sendRelay wraps msg in onion layers 0..target and sends it on the circuit.
func (c *Circuit) sendRelay(target int, msg *protocol.RelayMsg) error {
	c.sendMu.Lock()
	defer c.sendMu.Unlock()
	if msg.Command == protocol.RelayData && c.dataSeal != nil {
		msg.Data = c.dataSeal.Seal(msg.Data)
	}
	body, err := msg.Encode()
	if err != nil {
		return err
	}
	cur := protocol.SealForwardLayer(c.fwd[target], true, body)
	for i := target - 1; i >= 0; i-- {
		cur = protocol.SealForwardLayer(c.fwd[i], false, cur)
	}
	return c.conn.WriteCell(&protocol.Cell{
		CircID:  c.circID,
		Command: protocol.CmdRelay,
		Payload: cur,
	})
}

// readBackward reads one cell and peels layers until it finds a relay
// message addressed to the client.
func (c *Circuit) readBackward() (int, *protocol.RelayMsg, error) {
	cell, err := c.conn.ReadCell()
	if err != nil {
		return 0, nil, err
	}
	switch cell.Command {
	case protocol.CmdRelay:
	case protocol.CmdDestroy:
		return 0, nil, errors.New("circuit destroyed by relay")
	default:
		return 0, nil, fmt.Errorf("unexpected cell command %d", cell.Command)
	}
	cur := cell.Payload
	for i, layer := range c.back {
		final, inner, err := protocol.OpenForwardLayer(layer, cur)
		if err != nil {
			return 0, nil, fmt.Errorf("client: decrypt hop %d: %w", i, err)
		}
		if final {
			msg, err := protocol.DecodeRelayMsg(inner)
			if err != nil {
				return 0, nil, err
			}
			return i, msg, nil
		}
		cur = inner
	}
	return 0, nil, errors.New("client: no final layer in relay cell")
}

func (c *Circuit) readLoop() {
	for {
		_, msg, err := c.readBackward()
		if err != nil {
			c.fail(err)
			return
		}
		if err := c.dispatch(msg); err != nil {
			c.fail(err)
			return
		}
	}
}

func (c *Circuit) dispatch(msg *protocol.RelayMsg) error {
	c.mu.Lock()
	st := c.streams[msg.StreamID]
	open := c.dataOpen
	accept := c.acceptCh
	c.mu.Unlock()

	if msg.Command == protocol.RelayBegin {
		if accept != nil && st == nil {
			if st = c.acceptRemoteStream(msg.StreamID, string(msg.Data)); st != nil {
				select {
				case accept <- st:
				default:
				}
			}
		}
		return nil
	}
	if st == nil {
		if msg.StreamID == 0 {
			select {
			case c.ctrlCh <- msg:
			default:
			}
		}
		return nil
	}
	switch msg.Command {
	case protocol.RelayConnected:
		st.markConnected()
	case protocol.RelayData:
		data := msg.Data
		if open != nil {
			plain, err := open.Open(msg.Data)
			if err != nil {
				return fmt.Errorf("client: end-to-end data decryption failed: %w", err)
			}
			data = plain
		}
		st.pushData(data)
	case protocol.RelayEnd:
		st.remoteEnd(msg.Data)
	}
	return nil
}

// acceptRemoteStream registers a stream initiated by the remote end
// (RELAY_BEGIN) and acknowledges it with RELAY_CONNECTED.
func (c *Circuit) acceptRemoteStream(id uint16, target string) *Stream {
	c.mu.Lock()
	if c.closed || c.streams == nil {
		c.mu.Unlock()
		return nil
	}
	if _, exists := c.streams[id]; exists {
		c.mu.Unlock()
		return nil
	}
	st := newStream(c, id)
	st.target = target
	c.streams[id] = st
	c.mu.Unlock()
	if err := c.sendRelay(c.lastHop(), &protocol.RelayMsg{
		Command:  protocol.RelayConnected,
		StreamID: id,
	}); err != nil {
		c.mu.Lock()
		delete(c.streams, id)
		c.mu.Unlock()
		return nil
	}
	st.markConnected()
	return st
}

// Target returns the destination string supplied by the remote stream opener.
// It is used by hidden services for virtual port mapping.
func (s *Stream) Target() string { return s.target }

// Control returns the channel of control relay messages (StreamID 0)
// addressed to this circuit's origin, such as RENDEZVOUS2 or INTRODUCE2.
func (c *Circuit) Control() <-chan *protocol.RelayMsg { return c.ctrlCh }

// SendControl sends a control relay message to the circuit's last hop.
func (c *Circuit) SendControl(cmd byte, data []byte) error {
	return c.sendRelay(c.lastHop(), &protocol.RelayMsg{
		Command:  cmd,
		StreamID: 0,
		Data:     data,
	})
}

// EnableAccept puts the circuit in server mode: streams opened by the remote
// end (RELAY_BEGIN) are delivered on the returned channel.
func (c *Circuit) EnableAccept() <-chan *Stream {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.acceptCh == nil {
		c.acceptCh = make(chan *Stream, 32)
	}
	return c.acceptCh
}

// SetDataLayers installs optional end-to-end encryption on stream DATA
// payloads: seal is used for outgoing DATA, open for incoming DATA.
func (c *Circuit) SetDataLayers(seal, open *protocol.Layer) {
	c.sendMu.Lock()
	c.dataSeal = seal
	c.sendMu.Unlock()
	c.mu.Lock()
	c.dataOpen = open
	c.mu.Unlock()
}

// OpenStream opens a TCP stream through the exit relay to addr ("host:port").
func (c *Circuit) OpenStream(addr string) (*Stream, error) {
	if !strings.HasSuffix(strings.ToLower(addr), ".bnw") {
		if _, _, err := net.SplitHostPort(addr); err != nil {
			return nil, fmt.Errorf("client: bad target address %q", addr)
		}
	}
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil, net.ErrClosed
	}
	var id uint16
	for {
		c.nextStream++
		if c.nextStream == 0 {
			c.nextStream = 1
		}
		id = c.nextStream
		if _, exists := c.streams[id]; !exists {
			break
		}
	}
	st := newStream(c, id)
	c.streams[id] = st
	c.mu.Unlock()

	target := len(c.fwd) - 1
	if err := c.sendRelay(target, &protocol.RelayMsg{
		Command:  protocol.RelayBegin,
		StreamID: id,
		Data:     []byte(addr),
	}); err != nil {
		c.removeStream(id)
		st.remoteClose(err)
		return nil, err
	}

	select {
	case err := <-st.connectCh:
		if err != nil {
			c.removeStream(id)
			return nil, err
		}
		return st, nil
	case <-time.After(15 * time.Second):
		c.removeStream(id)
		st.remoteClose(errors.New("stream connect timeout"))
		return nil, errors.New("client: stream connect timeout")
	}
}

func (c *Circuit) removeStream(id uint16) {
	c.mu.Lock()
	delete(c.streams, id)
	c.mu.Unlock()
}

// lastHop returns the index of the exit hop.
func (c *Circuit) lastHop() int { return len(c.fwd) - 1 }

// Path returns a human readable circuit path.
func (c *Circuit) Path() string {
	parts := make([]string, len(c.relays))
	for i, r := range c.relays {
		parts[i] = fmt.Sprintf("%s(%s)", r.Nickname, r.Address)
	}
	return strings.Join(parts, " -> ")
}

// Relays returns the relays used by this circuit.
func (c *Circuit) Relays() []directory.RelayDescriptor {
	return append([]directory.RelayDescriptor(nil), c.relays...)
}

// Done is closed when the circuit is closed or fails.
func (c *Circuit) Done() <-chan struct{} { return c.done }

// Close tears down the circuit and all its streams.
func (c *Circuit) Close() error {
	c.closeOnce.Do(func() {
		_ = c.conn.WriteCell(&protocol.Cell{CircID: c.circID, Command: protocol.CmdDestroy})
		c.mu.Lock()
		c.closed = true
		streams := c.streams
		c.streams = make(map[uint16]*Stream)
		c.mu.Unlock()
		for _, st := range streams {
			st.remoteClose(net.ErrClosed)
		}
		close(c.done)
		_ = c.conn.Close()
	})
	return nil
}

func (c *Circuit) fail(err error) {
	c.closeOnce.Do(func() {
		c.mu.Lock()
		c.closed = true
		streams := c.streams
		c.streams = make(map[uint16]*Stream)
		c.mu.Unlock()
		for _, st := range streams {
			st.remoteClose(err)
		}
		close(c.done)
		_ = c.conn.Close()
	})
}
