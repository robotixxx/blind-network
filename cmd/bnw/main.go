// Command bnw is the Blind Network (B.N.W) node CLI.
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"bnw/internal/client"
	"bnw/internal/directory"
	"bnw/internal/hidden"
	"bnw/internal/relay"
)

func main() {
	log.SetFlags(log.Ltime)
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	var err error
	switch os.Args[1] {
	case "dir":
		err = runDir(os.Args[2:])
	case "relay":
		err = runRelay(os.Args[2:])
	case "fetch":
		err = runFetch(os.Args[2:])
	case "proxy":
		err = runProxy(os.Args[2:])
	case "serve":
		err = runServe(os.Args[2:])
	case "version", "--version", "-version":
		fmt.Println("BNW 0.0.3")
	case "help", "-h", "--help":
		usage()
	default:
		usage()
		os.Exit(2)
	}
	if err != nil {
		log.Fatalf("bnw %s: %v", os.Args[1], err)
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, `Blind Network (B.N.W)

Usage:
  bnw version
  bnw dir   [-listen 127.0.0.1:7000] [-key data/dir.key] [-state data/directory-state.json]
  bnw relay [-nick NAME] [-listen 127.0.0.1:7001] [-advertise host:port]
            [-dir http://127.0.0.1:7000] [-dir-pub data/dir.key.pub] [-identity data/relay.key]
            [-tor-socks 127.0.0.1:9150] [-disable-exit]
  bnw fetch [-dir http://127.0.0.1:7000] [-dir-pub data/dir.key.pub] [-hops 3] <url>
  bnw proxy [-listen 127.0.0.1:5165] [-dir http://127.0.0.1:7000]
            [-dir-pub data/dir.key.pub] [-hops 3]
  bnw serve [-identity data/service.key] [-target 127.0.0.1:1565] [-intros 2]
            [-dir http://127.0.0.1:7000] [-dir-pub data/dir.key.pub]

All commands accept -config bnwrc; command-line flags override config values.
URLs whose host ends in .bnw are fetched through a hidden service rendezvous.`)
}

func runProxy(args []string) error {
	configPath, cfg, err := loadConfig(args)
	if err != nil {
		return err
	}
	fs := flag.NewFlagSet("proxy", flag.ContinueOnError)
	fs.String("config", configPath, "BNW config file (Torrc-style directives)")
	listen := fs.String("listen", listenAddress(cfg.get("SocksPort", ""), "127.0.0.1:5165"), "local SOCKS5 listen address")
	dirURL := fs.String("dir", cfg.get("DirectoryURL", "http://127.0.0.1:7000"), "directory base URL")
	dirPubPath := fs.String("dir-pub", cfg.get("DirectoryPublicKey", "data/dir.key.pub"), "directory public key file")
	hopDefault, err := cfg.getInt("CircuitHops", 3)
	if err != nil {
		return err
	}
	hops := fs.Int("hops", hopDefault, "circuit length (1-3)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	torProxy, err := cfg.torProxy()
	if err != nil {
		return err
	}
	dirPub, err := directory.LoadPubKey(*dirPubPath)
	if err != nil {
		return err
	}
	cl, err := client.New(client.Config{DirURL: *dirURL, DirPub: dirPub, NumHops: *hops, TorProxy: torProxy})
	if err != nil {
		return err
	}
	circ, err := cl.BuildCircuit(nil)
	if err != nil {
		return err
	}
	defer circ.Close()
	ln, err := net.Listen("tcp", *listen)
	if err != nil {
		return err
	}
	defer ln.Close()
	log.Printf("SOCKS5 proxy listening on %s; circuit: %s", ln.Addr(), circ.Path())
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGINT, syscall.SIGTERM)
	go func() {
		<-stop
		_ = ln.Close()
	}()
	for {
		conn, err := ln.Accept()
		if err != nil {
			return nil
		}
		go handleSOCKS(conn, circ, cl)
	}
}

func handleSOCKS(conn net.Conn, circ *client.Circuit, cl *client.Client) {
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(15 * time.Second))
	var head [2]byte
	if _, err := io.ReadFull(conn, head[:]); err != nil || head[0] != 5 {
		return
	}
	methods := make([]byte, int(head[1]))
	if _, err := io.ReadFull(conn, methods); err != nil {
		return
	}
	noAuth := false
	for _, method := range methods {
		if method == 0 {
			noAuth = true
			break
		}
	}
	if !noAuth {
		_, _ = conn.Write([]byte{5, 0xff})
		return
	}
	if _, err := conn.Write([]byte{5, 0}); err != nil {
		return
	}
	var req [4]byte
	if _, err := io.ReadFull(conn, req[:]); err != nil || req[0] != 5 || req[1] != 1 {
		return
	}
	var host string
	switch req[3] {
	case 1:
		b := make([]byte, 4)
		if _, err := io.ReadFull(conn, b); err != nil {
			return
		}
		host = net.IP(b).String()
	case 4:
		b := make([]byte, 16)
		if _, err := io.ReadFull(conn, b); err != nil {
			return
		}
		host = net.IP(b).String()
	case 3:
		var n [1]byte
		if _, err := io.ReadFull(conn, n[:]); err != nil {
			return
		}
		b := make([]byte, int(n[0]))
		if _, err := io.ReadFull(conn, b); err != nil {
			return
		}
		host = string(b)
	default:
		_, _ = conn.Write([]byte{5, 8, 0, 1, 0, 0, 0, 0, 0, 0})
		return
	}
	var portBytes [2]byte
	if _, err := io.ReadFull(conn, portBytes[:]); err != nil {
		return
	}
	port := uint16(portBytes[0])<<8 | uint16(portBytes[1])
	_ = conn.SetDeadline(time.Time{})

	var stream *client.Stream
	if strings.HasSuffix(strings.ToLower(host), ".bnw") {
		// .bnw names are resolved through a hidden-service rendezvous.
		d := &hidden.Dialer{Client: cl, Timeout: 25 * time.Second}
		sess, err := d.Dial(strings.ToLower(host))
		if err != nil {
			_, _ = conn.Write([]byte{5, 4, 0, 1, 0, 0, 0, 0, 0, 0})
			return
		}
		defer sess.Close()
		stream, err = sess.OpenStreamPort(port)
		if err != nil {
			_, _ = conn.Write([]byte{5, 5, 0, 1, 0, 0, 0, 0, 0, 0})
			return
		}
	} else {
		var err error
		stream, err = circ.OpenStream(net.JoinHostPort(host, fmt.Sprint(port)))
		if err != nil {
			_, _ = conn.Write([]byte{5, 5, 0, 1, 0, 0, 0, 0, 0, 0})
			return
		}
	}
	defer stream.Close()
	if _, err := conn.Write([]byte{5, 0, 0, 1, 0, 0, 0, 0, 0, 0}); err != nil {
		return
	}
	done := make(chan struct{}, 2)
	go func() { _, _ = io.Copy(stream, conn); done <- struct{}{} }()
	go func() { _, _ = io.Copy(conn, stream); done <- struct{}{} }()
	<-done
}

func runDir(args []string) error {
	configPath, cfg, err := loadConfig(args)
	if err != nil {
		return err
	}
	fs := flag.NewFlagSet("dir", flag.ContinueOnError)
	fs.String("config", configPath, "BNW config file (Torrc-style directives)")
	listen := fs.String("listen", listenAddress(cfg.get("DirectoryListen", ""), "127.0.0.1:7000"), "listen address")
	keyPath := fs.String("key", cfg.get("DirectoryKey", "data/dir.key"), "directory signing key file (created if missing)")
	statePath := fs.String("state", cfg.get("DirectoryState", "data/directory-state.json"), "directory relay and service state file")
	if err := fs.Parse(args); err != nil {
		return err
	}
	priv, err := directory.LoadOrCreateKey(*keyPath)
	if err != nil {
		return err
	}
	log.Printf("directory public key saved to %s.pub", *keyPath)
	srv, err := directory.NewPersistentServer(priv, *statePath)
	if err != nil {
		return err
	}
	return srv.ListenAndServe(*listen)
}

func runRelay(args []string) error {
	configPath, cfg, err := loadConfig(args)
	if err != nil {
		return err
	}
	fs := flag.NewFlagSet("relay", flag.ContinueOnError)
	fs.String("config", configPath, "BNW config file (Torrc-style directives)")
	nickname := fs.String("nick", cfg.get("RelayNickname", "relay"), "relay nickname")
	listen := fs.String("listen", listenAddress(cfg.get("RelayListen", ""), "127.0.0.1:7001"), "listen address")
	advertise := fs.String("advertise", cfg.get("RelayAdvertise", ""), "address advertised to the directory (defaults to listen)")
	dirURL := fs.String("dir", cfg.get("DirectoryURL", "http://127.0.0.1:7000"), "directory base URL")
	dirPubPath := fs.String("dir-pub", cfg.get("DirectoryPublicKey", "data/dir.key.pub"), "directory public key file")
	idPath := fs.String("identity", cfg.get("RelayIdentity", "data/relay.key"), "relay Ed25519 identity key file")
	torProxyDefault, err := cfg.torProxy()
	if err != nil {
		return err
	}
	torProxy := fs.String("tor-socks", torProxyDefault, "optional SOCKS5 proxy for outbound relay links")
	disableExitDefault, err := cfg.getBool("DisableExit", false)
	if err != nil {
		return err
	}
	disableExit := fs.Bool("disable-exit", disableExitDefault, "reject ordinary exit streams (hidden-service rendezvous still works)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	dirPub, err := directory.LoadPubKey(*dirPubPath)
	if err != nil {
		return err
	}
	id, err := relay.LoadOrCreateIdentity(*idPath)
	if err != nil {
		return err
	}
	r, err := relay.New(relay.Config{
		Nickname:    *nickname,
		Listen:      *listen,
		Advertise:   *advertise,
		DirURL:      *dirURL,
		DirPub:      dirPub,
		Identity:    id,
		TorProxy:    *torProxy,
		DisableExit: *disableExit,
	})
	if err != nil {
		return err
	}
	if _, err := r.Listen(); err != nil {
		return err
	}

	stop := make(chan struct{})
	go r.RegisterLoop(stop, 10*time.Second)

	sigC := make(chan os.Signal, 1)
	signal.Notify(sigC, syscall.SIGINT, syscall.SIGTERM)
	go func() {
		<-sigC
		close(stop)
		_ = r.Close()
	}()

	return r.Serve()
}

func runFetch(args []string) error {
	configPath, cfg, err := loadConfig(args)
	if err != nil {
		return err
	}
	fs := flag.NewFlagSet("fetch", flag.ContinueOnError)
	fs.String("config", configPath, "BNW config file (Torrc-style directives)")
	dirURL := fs.String("dir", cfg.get("DirectoryURL", "http://127.0.0.1:7000"), "directory base URL")
	dirPubPath := fs.String("dir-pub", cfg.get("DirectoryPublicKey", "data/dir.key.pub"), "directory public key file")
	hopDefault, err := cfg.getInt("CircuitHops", 3)
	if err != nil {
		return err
	}
	hops := fs.Int("hops", hopDefault, "circuit length (1-3)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	torProxy, err := cfg.torProxy()
	if err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return errors.New("usage: bnw fetch [flags] <url>")
	}
	target := fs.Arg(0)

	dirPub, err := directory.LoadPubKey(*dirPubPath)
	if err != nil {
		return err
	}
	cl, err := client.New(client.Config{
		DirURL:   *dirURL,
		DirPub:   dirPub,
		NumHops:  *hops,
		TorProxy: torProxy,
	})
	if err != nil {
		return err
	}
	u, err := url.Parse(target)
	if err != nil {
		return err
	}
	host := strings.ToLower(u.Hostname())
	if strings.HasSuffix(host, ".bnw") {
		// Hidden service: rendezvous with the .bnw service instead of using
		// an exit relay.
		d := &hidden.Dialer{Client: cl}
		sess, err := d.Dial(host)
		if err != nil {
			return err
		}
		defer sess.Close()
		fmt.Fprintf(os.Stderr, "BNW rendezvous circuit: %s\n", sess.Path())
		resp, err := sess.HTTPClient(0).Get(target)
		if err != nil {
			return err
		}
		return printResponse(resp)
	}

	circ, err := cl.BuildCircuit(nil)
	if err != nil {
		return err
	}
	defer circ.Close()
	fmt.Fprintf(os.Stderr, "BNW circuit: %s\n", circ.Path())

	resp, err := circ.HTTPClient(0).Get(target)
	if err != nil {
		return err
	}
	return printResponse(resp)
}

func printResponse(resp *http.Response) error {
	defer resp.Body.Close()
	fmt.Fprintf(os.Stderr, "HTTP %s\n", resp.Status)
	_, err := io.Copy(os.Stdout, resp.Body)
	return err
}

func runServe(args []string) error {
	configPath, cfg, err := loadConfig(args)
	if err != nil {
		return err
	}
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	fs.String("config", configPath, "BNW config file (Torrc-style directives)")
	idPath := fs.String("identity", cfg.get("ServiceIdentity", "data/service.key"), "service Ed25519 identity key file (created if missing)")
	target := fs.String("target", listenAddress(cfg.get("ServiceTarget", ""), "127.0.0.1:1565"), "local TCP address to proxy streams to")
	introDefault, err := cfg.getInt("IntroductionPoints", 2)
	if err != nil {
		return err
	}
	intros := fs.Int("intros", introDefault, "number of introduction points")
	dirURL := fs.String("dir", cfg.get("DirectoryURL", "http://127.0.0.1:7000"), "directory base URL")
	dirPubPath := fs.String("dir-pub", cfg.get("DirectoryPublicKey", "data/dir.key.pub"), "directory public key file")
	hopDefault, err := cfg.getInt("CircuitHops", 3)
	if err != nil {
		return err
	}
	if err := fs.Parse(args); err != nil {
		return err
	}
	torProxy, err := cfg.torProxy()
	if err != nil {
		return err
	}
	servicePorts, err := cfg.servicePorts()
	if err != nil {
		return err
	}
	dirPub, err := directory.LoadPubKey(*dirPubPath)
	if err != nil {
		return err
	}
	id, err := relay.LoadOrCreateIdentity(*idPath)
	if err != nil {
		return err
	}
	cl, err := client.New(client.Config{DirURL: *dirURL, DirPub: dirPub, NumHops: hopDefault, TorProxy: torProxy})
	if err != nil {
		return err
	}
	svc, err := hidden.NewService(hidden.ServiceConfig{
		Identity: id,
		Client:   cl,
		Target:   *target,
		Ports:    servicePorts,
		NumIntro: *intros,
	})
	if err != nil {
		return err
	}
	if err := svc.Establish(); err != nil {
		return err
	}
	fmt.Println(svc.Address())

	stop := make(chan struct{})
	sigC := make(chan os.Signal, 1)
	signal.Notify(sigC, syscall.SIGINT, syscall.SIGTERM)
	go func() {
		<-sigC
		close(stop)
	}()
	go func() {
		t := time.NewTicker(30 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-stop:
				return
			case <-t.C:
				if err := svc.Publish(); err != nil {
					log.Printf("publish descriptor: %v", err)
				}
			}
		}
	}()
	return svc.Serve(stop)
}
