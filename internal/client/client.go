package client

import (
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"time"

	"bnw/internal/directory"
)

// Config configures a B.N.W client.
type Config struct {
	DirURL   string
	DirPub   ed25519.PublicKey
	NumHops  int
	TorProxy string // optional local SOCKS5 proxy for the first relay connection
	Logf     func(format string, args ...any)
}

// Client fetches consensus and builds onion circuits.
type Client struct {
	cfg  Config
	dir  *directory.Client
	logf func(format string, args ...any)
}

// New creates a client.
func New(cfg Config) (*Client, error) {
	if cfg.DirURL == "" {
		return nil, errors.New("client: directory URL required")
	}
	if len(cfg.DirPub) != ed25519.PublicKeySize {
		return nil, errors.New("client: directory public key required")
	}
	if cfg.NumHops == 0 {
		cfg.NumHops = 3
	}
	if cfg.NumHops < 1 || cfg.NumHops > 3 {
		return nil, fmt.Errorf("client: invalid hop count %d", cfg.NumHops)
	}
	logf := cfg.Logf
	if logf == nil {
		logf = log.Printf
	}
	dirClient := directory.NewClient(cfg.DirURL, cfg.DirPub)
	if cfg.TorProxy != "" {
		dirClient.HTTP = &http.Client{
			Timeout: 10 * time.Second,
			Transport: &http.Transport{
				DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
					return dialViaSOCKS5(ctx, cfg.TorProxy, addr)
				},
			},
		}
	}
	return &Client{
		cfg:  cfg,
		dir:  dirClient,
		logf: logf,
	}, nil
}

// Consensus fetches and verifies the directory consensus.
func (c *Client) Consensus() (*directory.Consensus, error) {
	return c.dir.FetchConsensus()
}

// BuildCircuit fetches a fresh consensus (if cons is nil) and builds a
// 3-hop onion circuit through randomly chosen distinct relays.
func (c *Client) BuildCircuit(cons *directory.Consensus) (*Circuit, error) {
	var err error
	if cons == nil {
		cons, err = c.dir.FetchConsensus()
		if err != nil {
			return nil, err
		}
	}
	hops, err := pickHops(cons.Relays, c.cfg.NumHops)
	if err != nil {
		return nil, err
	}
	circ, err := newCircuit(hops, c.cfg.TorProxy)
	if err != nil {
		return nil, err
	}
	c.logf("circuit built: %s", circ.Path())
	return circ, nil
}

// BuildCircuitVia builds a circuit whose last hop is the relay at exitAddr.
func (c *Client) BuildCircuitVia(cons *directory.Consensus, exitAddr string) (*Circuit, error) {
	var err error
	if cons == nil {
		cons, err = c.dir.FetchConsensus()
		if err != nil {
			return nil, err
		}
	}
	var exit directory.RelayDescriptor
	var others []directory.RelayDescriptor
	found := false
	for _, r := range cons.Relays {
		if !found && r.Address == exitAddr {
			exit = r
			found = true
			continue
		}
		others = append(others, r)
	}
	if !found {
		return nil, fmt.Errorf("client: relay %s not in consensus", exitAddr)
	}
	need := c.cfg.NumHops - 1
	if len(others) < need {
		return nil, fmt.Errorf("client: need %d relays, consensus has %d", c.cfg.NumHops, len(cons.Relays))
	}
	prefix, err := pickHops(others, need)
	if err != nil {
		return nil, err
	}
	hops := append(prefix, exit)
	circ, err := newCircuit(hops, c.cfg.TorProxy)
	if err != nil {
		return nil, err
	}
	c.logf("circuit built via %s: %s", exitAddr, circ.Path())
	return circ, nil
}

// PublishService uploads a signed hidden service descriptor.
func (c *Client) PublishService(d *directory.ServiceDescriptor) error {
	return c.dir.PublishService(d)
}

// FetchService downloads and verifies the descriptor for a .bnw address.
func (c *Client) FetchService(addr string) (*directory.ServiceDescriptor, error) {
	return c.dir.FetchService(addr)
}
