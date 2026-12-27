package e2e_test

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"bnw/internal/client"
	"bnw/internal/directory"
	"bnw/internal/relay"
)

type testNet struct {
	dirURL string
	dirPub ed25519.PublicKey
	relays []*relay.Relay
	target *httptest.Server
}

func startTestNet(t *testing.T, nRelays int) *testNet {
	t.Helper()

	dpub, dpriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	dirSrv := httptest.NewServer(directory.NewServer(dpriv).Handler())
	t.Cleanup(dirSrv.Close)

	tn := &testNet{dirURL: dirSrv.URL, dirPub: dpub}
	for i := 0; i < nRelays; i++ {
		_, id, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		r, err := relay.New(relay.Config{
			Nickname: fmt.Sprintf("relay%d", i+1),
			Listen:   "127.0.0.1:0",
			DirURL:   dirSrv.URL,
			DirPub:   dpub,
			Identity: id,
			Logf:     func(string, ...any) {},
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := r.Listen(); err != nil {
			t.Fatal(err)
		}
		go func() { _ = r.Serve() }()
		t.Cleanup(func() { _ = r.Close() })
		if err := r.RegisterOnce(); err != nil {
			t.Fatal(err)
		}
		tn.relays = append(tn.relays, r)
	}
	return tn
}

func (tn *testNet) newClient(t *testing.T) *client.Client {
	t.Helper()
	cl, err := client.New(client.Config{
		DirURL: tn.dirURL,
		DirPub: tn.dirPub,
		Logf:   func(string, ...any) {},
	})
	if err != nil {
		t.Fatal(err)
	}
	return cl
}

func TestThreeHopCircuitFetch(t *testing.T) {
	tn := startTestNet(t, 3)

	payload := []byte("Salam from the origin server inside B.N.W!\n")
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		_, _ = w.Write(payload)
	}))
	defer target.Close()

	cl := tn.newClient(t)
	circ, err := cl.BuildCircuit(nil)
	if err != nil {
		t.Fatal(err)
	}
	defer circ.Close()
	if len(circ.Relays()) != 3 {
		t.Fatalf("got %d hops, want 3", len(circ.Relays()))
	}

	resp, err := circ.HTTPClient(0).Get(target.URL + "/hello")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != 200 || string(body) != string(payload) {
		t.Fatalf("status=%d body=%q", resp.StatusCode, body)
	}
}

func TestThreeHopLargeTransfer(t *testing.T) {
	tn := startTestNet(t, 3)

	big := make([]byte, 200*1024)
	if _, err := rand.Read(big); err != nil {
		t.Fatal(err)
	}
	wantHash := sha256.Sum256(big)
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(big)
	}))
	defer target.Close()

	cl := tn.newClient(t)
	circ, err := cl.BuildCircuit(nil)
	if err != nil {
		t.Fatal(err)
	}
	defer circ.Close()

	hc := circ.HTTPClient(30 * time.Second)
	resp, err := hc.Get(target.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	got, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != len(big) {
		t.Fatalf("got %d bytes, want %d", len(got), len(big))
	}
	if sha256.Sum256(got) != wantHash {
		t.Fatal("payload checksum mismatch")
	}
}

func TestStreamSurvivesRejectedTarget(t *testing.T) {
	tn := startTestNet(t, 3)

	cl := tn.newClient(t)
	circ, err := cl.BuildCircuit(nil)
	if err != nil {
		t.Fatal(err)
	}
	defer circ.Close()

	// Nothing listens on this port: the exit must reply with RELAY_END.
	if _, err := circ.OpenStream("127.0.0.1:1"); err == nil {
		t.Fatal("expected error connecting to closed port")
	} else if !strings.Contains(err.Error(), "stream") {
		t.Logf("OpenStream error: %v", err)
	}

	// Circuit must still be usable afterwards.
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("ok"))
	}))
	defer target.Close()
	resp, err := circ.HTTPClient(0).Get(target.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if string(body) != "ok" {
		t.Fatalf("body=%q", body)
	}
}
