package client

import (
	"bytes"
	"errors"
	"io"
	"net"
	"os"
	"sync"
	"time"

	"bnw/internal/protocol"
)

// Stream is a bidirectional byte stream tunnelled through a circuit's exit.
// It implements net.Conn.
type Stream struct {
	circ   *Circuit
	id     uint16
	target string

	mu            sync.Mutex
	buf           bytes.Buffer
	connected     bool
	connectCh     chan error
	readErr       error // set once the stream cannot be read anymore
	writeErr      error // set once the stream cannot be written anymore
	readDeadline  time.Time
	writeDeadline time.Time
	ownedCircuit  bool
	notify        chan struct{}
}

func newStream(c *Circuit, id uint16) *Stream {
	return &Stream{
		circ:      c,
		id:        id,
		connectCh: make(chan error, 1),
		notify:    make(chan struct{}, 1),
	}
}

func (s *Stream) signal() {
	select {
	case s.notify <- struct{}{}:
	default:
	}
}

func (s *Stream) markConnected() {
	s.mu.Lock()
	if s.connected {
		s.mu.Unlock()
		return
	}
	s.connected = true
	s.mu.Unlock()
	select {
	case s.connectCh <- nil:
	default:
	}
}

func (s *Stream) pushData(data []byte) {
	s.mu.Lock()
	if s.readErr == nil {
		s.buf.Write(data)
	}
	s.mu.Unlock()
	s.signal()
}

// remoteEnd is called when the exit relay sends RELAY_END.
func (s *Stream) remoteEnd(reason []byte) {
	s.mu.Lock()
	if s.readErr == nil {
		s.readErr = io.EOF
	}
	if s.writeErr == nil {
		s.writeErr = io.ErrClosedPipe
	}
	wasConnected := s.connected
	s.connected = true
	s.mu.Unlock()
	if !wasConnected {
		msg := "stream closed by exit"
		if len(reason) > 0 {
			msg += ": " + string(reason)
		}
		select {
		case s.connectCh <- errors.New(msg):
		default:
		}
	}
	s.signal()
}

// remoteClose is called when the circuit or stream is torn down locally.
func (s *Stream) remoteClose(err error) {
	s.mu.Lock()
	if s.readErr == nil {
		s.readErr = err
	}
	if s.writeErr == nil {
		s.writeErr = err
	}
	wasConnected := s.connected
	s.connected = true
	s.mu.Unlock()
	if !wasConnected {
		select {
		case s.connectCh <- err:
		default:
		}
	}
	s.signal()
}

// Read implements net.Conn.
func (s *Stream) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	for {
		s.mu.Lock()
		if s.buf.Len() > 0 {
			n, _ := s.buf.Read(p)
			s.mu.Unlock()
			return n, nil
		}
		if s.readErr != nil {
			err := s.readErr
			s.mu.Unlock()
			return 0, err
		}
		dl := s.readDeadline
		s.mu.Unlock()

		if !dl.IsZero() && !time.Now().Before(dl) {
			return 0, os.ErrDeadlineExceeded
		}
		var timerC <-chan time.Time
		var timer *time.Timer
		if !dl.IsZero() {
			timer = time.NewTimer(time.Until(dl))
			timerC = timer.C
		}
		select {
		case <-s.notify:
			if timer != nil {
				timer.Stop()
			}
		case <-timerC:
			return 0, os.ErrDeadlineExceeded
		}
	}
}

// Write implements net.Conn, splitting data into relay-sized chunks.
func (s *Stream) Write(p []byte) (int, error) {
	total := 0
	for len(p) > 0 {
		s.mu.Lock()
		if s.writeErr != nil {
			err := s.writeErr
			s.mu.Unlock()
			return total, err
		}
		dl := s.writeDeadline
		s.mu.Unlock()
		if !dl.IsZero() && !time.Now().Before(dl) {
			return total, os.ErrDeadlineExceeded
		}

		// Leave room for the optional end-to-end AEAD tag.
		maxChunk := protocol.RelayMaxData - protocol.AEADOverhead
		n := len(p)
		if n > maxChunk {
			n = maxChunk
		}
		chunk := append([]byte(nil), p[:n]...)
		if err := s.circ.sendRelay(s.circ.lastHop(), &protocol.RelayMsg{
			Command:  protocol.RelayData,
			StreamID: s.id,
			Data:     chunk,
		}); err != nil {
			return total, err
		}
		total += n
		p = p[n:]
	}
	return total, nil
}

// Close implements net.Conn.
func (s *Stream) Close() error {
	s.mu.Lock()
	already := s.writeErr != nil
	if s.writeErr == nil {
		s.writeErr = net.ErrClosed
	}
	if s.readErr == nil {
		s.readErr = net.ErrClosed
	}
	s.mu.Unlock()
	if !already {
		_ = s.circ.sendRelay(s.circ.lastHop(), &protocol.RelayMsg{
			Command:  protocol.RelayEnd,
			StreamID: s.id,
		})
	}
	s.circ.removeStream(s.id)
	s.signal()
	if s.ownedCircuit {
		_ = s.circ.Close()
	}
	return nil
}

type streamAddr string

func (a streamAddr) Network() string { return "bnw" }
func (a streamAddr) String() string  { return string(a) }

func (s *Stream) LocalAddr() net.Addr  { return streamAddr("bnw-client") }
func (s *Stream) RemoteAddr() net.Addr { return streamAddr("bnw-exit") }

func (s *Stream) SetDeadline(t time.Time) error {
	s.mu.Lock()
	s.readDeadline = t
	s.writeDeadline = t
	s.mu.Unlock()
	s.signal()
	return nil
}

func (s *Stream) SetReadDeadline(t time.Time) error {
	s.mu.Lock()
	s.readDeadline = t
	s.mu.Unlock()
	s.signal()
	return nil
}

func (s *Stream) SetWriteDeadline(t time.Time) error {
	s.mu.Lock()
	s.writeDeadline = t
	s.mu.Unlock()
	return nil
}
