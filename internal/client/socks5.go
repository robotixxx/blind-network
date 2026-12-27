package client

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"time"
)

// dialViaSOCKS5 connects to target through a local no-auth SOCKS5 proxy.
// Domain names are sent to the proxy for remote resolution.
func dialViaSOCKS5(ctx context.Context, proxyAddr, target string) (net.Conn, error) {
	d := net.Dialer{Timeout: 10 * time.Second}
	conn, err := d.DialContext(ctx, "tcp", proxyAddr)
	if err != nil {
		return nil, fmt.Errorf("client: dial Tor SOCKS proxy %s: %w", proxyAddr, err)
	}
	fail := func(err error) (net.Conn, error) {
		_ = conn.Close()
		return nil, err
	}
	_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
	if _, err := conn.Write([]byte{5, 1, 0}); err != nil {
		return fail(err)
	}
	var greeting [2]byte
	if _, err := io.ReadFull(conn, greeting[:]); err != nil {
		return fail(err)
	}
	if greeting[0] != 5 || greeting[1] != 0 {
		return fail(errors.New("client: Tor SOCKS proxy must allow no-auth SOCKS5"))
	}
	host, portText, err := net.SplitHostPort(target)
	if err != nil {
		return fail(fmt.Errorf("client: invalid relay address %q: %w", target, err))
	}
	port, err := strconv.ParseUint(portText, 10, 16)
	if err != nil || port == 0 {
		return fail(fmt.Errorf("client: invalid relay port %q", portText))
	}
	request := []byte{5, 1, 0}
	if ip := net.ParseIP(host); ip != nil {
		if v4 := ip.To4(); v4 != nil {
			request = append(request, 1)
			request = append(request, v4...)
		} else {
			request = append(request, 4)
			request = append(request, ip.To16()...)
		}
	} else {
		if len(host) == 0 || len(host) > 255 {
			return fail(errors.New("client: invalid SOCKS5 target hostname length"))
		}
		request = append(request, 3, byte(len(host)))
		request = append(request, host...)
	}
	var p [2]byte
	binary.BigEndian.PutUint16(p[:], uint16(port))
	request = append(request, p[:]...)
	if _, err := conn.Write(request); err != nil {
		return fail(err)
	}
	var reply [4]byte
	if _, err := io.ReadFull(conn, reply[:]); err != nil {
		return fail(err)
	}
	if reply[0] != 5 || reply[1] != 0 {
		return fail(fmt.Errorf("client: Tor SOCKS CONNECT failed with status %d", reply[1]))
	}
	switch reply[3] {
	case 1:
		var discard [6]byte
		if _, err := io.ReadFull(conn, discard[:]); err != nil {
			return fail(err)
		}
	case 4:
		var discard [18]byte
		if _, err := io.ReadFull(conn, discard[:]); err != nil {
			return fail(err)
		}
	case 3:
		var n [1]byte
		if _, err := io.ReadFull(conn, n[:]); err != nil {
			return fail(err)
		}
		if _, err := io.CopyN(io.Discard, conn, int64(n[0])+2); err != nil {
			return fail(err)
		}
	default:
		return fail(errors.New("client: Tor SOCKS proxy returned invalid address type"))
	}
	_ = conn.SetDeadline(time.Time{})
	return conn, nil
}
