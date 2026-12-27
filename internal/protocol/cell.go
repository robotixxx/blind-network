// Package protocol implements the B.N.W wire format: fixed-size cells,
// relay messages and the layered (onion) encryption primitives.
package protocol

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
)

const (
	Version = 1

	// MaxHops is the maximum number of relays in a circuit.
	MaxHops = 3

	// RelayMessageSize is the fixed size of an innermost relay message
	// (header + data + zero padding).
	RelayMessageSize = 480
	RelayHeaderSize  = 5 // command(1) + streamID(2) + length(2)
	RelayMaxData     = RelayMessageSize - RelayHeaderSize

	// AEADOverhead is the size added by one encryption layer (AES-256-GCM tag).
	AEADOverhead = 16
	// LayerFlagSize is the per-layer byte telling a relay whether the cell
	// is addressed to it (1) or must be forwarded to the next hop (0).
	LayerFlagSize = 1

	// MaxCellPayload is enough room for RelayMessageSize wrapped in MaxHops layers.
	MaxCellPayload = RelayMessageSize + MaxHops*(LayerFlagSize+AEADOverhead) // 531
	CellHeaderSize = 7                                                       // circID(4) + command(1) + payloadLength(2)
)

// Cell commands (link level).
const (
	CmdCreate  byte = 1 // initiator -> relay: DH public key
	CmdCreated byte = 2 // relay -> initiator: DH public key + auth
	CmdRelay   byte = 3 // onion-encrypted relay cell
	CmdDestroy byte = 4 // tear down circuit
)

// Relay commands (end-to-end, inside the onion layers).
const (
	RelayExtend    byte = 1 // client -> hop: extend circuit to another relay
	RelayExtended  byte = 2 // hop -> client: reply to EXTEND (contains CREATED payload)
	RelayBegin     byte = 3 // client -> exit: open TCP stream to "host:port"
	RelayConnected byte = 4 // exit -> client: stream established
	RelayData      byte = 5 // bidirectional stream data
	RelayEnd       byte = 6 // stream closed

	// Hidden service (.bnw) commands.
	RelayEstablishIntro         byte = 7  // service -> intro relay: register intro circuit
	RelayEstablishIntroAck      byte = 8  // intro relay -> service: registered
	RelayIntroduce              byte = 9  // client -> intro relay: introduce request
	RelayIntroduce2             byte = 10 // intro relay -> service: forwarded introduce request
	RelayEstablishRendezvous    byte = 11 // client -> rendezvous point: register cookie
	RelayRendezvous1            byte = 12 // service -> rendezvous point: link circuits
	RelayRendezvous2            byte = 13 // rendezvous point -> client: service handshake
	RelayEstablishRendezvousAck byte = 14 // rendezvous point -> client: cookie registered
)

// Cell is one fixed-header unit exchanged over a TCP link between nodes.
type Cell struct {
	CircID  uint32
	Command byte
	Payload []byte
}

// WriteCell encodes c and writes it to w in a single Write call.
func WriteCell(w io.Writer, c *Cell) error {
	if len(c.Payload) > MaxCellPayload {
		return fmt.Errorf("protocol: cell payload too large (%d > %d)", len(c.Payload), MaxCellPayload)
	}
	buf := make([]byte, CellHeaderSize+len(c.Payload))
	binary.BigEndian.PutUint32(buf[0:4], c.CircID)
	buf[4] = c.Command
	binary.BigEndian.PutUint16(buf[5:7], uint16(len(c.Payload)))
	copy(buf[CellHeaderSize:], c.Payload)
	_, err := w.Write(buf)
	return err
}

// ReadCell reads exactly one cell from r.
func ReadCell(r io.Reader) (*Cell, error) {
	var hdr [CellHeaderSize]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return nil, err
	}
	c := &Cell{
		CircID:  binary.BigEndian.Uint32(hdr[0:4]),
		Command: hdr[4],
	}
	length := int(binary.BigEndian.Uint16(hdr[5:7]))
	if length > MaxCellPayload {
		return nil, fmt.Errorf("protocol: invalid cell payload length %d", length)
	}
	c.Payload = make([]byte, length)
	if _, err := io.ReadFull(r, c.Payload); err != nil {
		return nil, err
	}
	return c, nil
}

// CellConn wraps a net.Conn with safe concurrent access to a cell stream.
type CellConn struct {
	conn net.Conn
	wmu  sync.Mutex
}

func NewCellConn(c net.Conn) *CellConn { return &CellConn{conn: c} }

func (cc *CellConn) WriteCell(c *Cell) error {
	cc.wmu.Lock()
	defer cc.wmu.Unlock()
	return WriteCell(cc.conn, c)
}

func (cc *CellConn) ReadCell() (*Cell, error) { return ReadCell(cc.conn) }

func (cc *CellConn) RemoteAddr() net.Addr { return cc.conn.RemoteAddr() }

func (cc *CellConn) Close() error { return cc.conn.Close() }

// RelayMsg is the plaintext carried inside the onion layers.
type RelayMsg struct {
	Command  byte
	StreamID uint16
	Data     []byte
}

var ErrBadRelayMsg = errors.New("protocol: malformed relay message")

// Encode serialises m into a RelayMessageSize-byte block (zero padded).
func (m *RelayMsg) Encode() ([]byte, error) {
	if len(m.Data) > RelayMaxData {
		return nil, fmt.Errorf("protocol: relay data too large (%d > %d)", len(m.Data), RelayMaxData)
	}
	buf := make([]byte, RelayMessageSize)
	buf[0] = m.Command
	binary.BigEndian.PutUint16(buf[1:3], m.StreamID)
	binary.BigEndian.PutUint16(buf[3:5], uint16(len(m.Data)))
	copy(buf[RelayHeaderSize:], m.Data)
	return buf, nil
}

// DecodeRelayMsg parses a RelayMessageSize-byte plaintext block.
func DecodeRelayMsg(b []byte) (*RelayMsg, error) {
	if len(b) != RelayMessageSize {
		return nil, ErrBadRelayMsg
	}
	length := int(binary.BigEndian.Uint16(b[3:5]))
	if length > RelayMaxData {
		return nil, ErrBadRelayMsg
	}
	data := make([]byte, length)
	copy(data, b[RelayHeaderSize:RelayHeaderSize+length])
	return &RelayMsg{
		Command:  b[0],
		StreamID: binary.BigEndian.Uint16(b[1:3]),
		Data:     data,
	}, nil
}
