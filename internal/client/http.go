package client

import (
	"context"
	"net"
	"net/http"
	"time"
)

// HTTPClient returns an *http.Client that opens a new stream through this
// circuit for every TCP connection it needs.
func (c *Circuit) HTTPClient(timeout time.Duration) *http.Client {
	tr := &http.Transport{
		Proxy: nil,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			return c.OpenStream(addr)
		},
		DisableKeepAlives: true,
	}
	if timeout <= 0 {
		timeout = 45 * time.Second
	}
	return &http.Client{Transport: tr, Timeout: timeout}
}
