package e2e_test

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"bnw/internal/hidden"
)

func TestHiddenServiceEndToEnd(t *testing.T) {
	tn := startTestNet(t, 3)

	big := make([]byte, 128*1024)
	if _, err := rand.Read(big); err != nil {
		t.Fatal(err)
	}
	wantBig := sha256.Sum256(big)

	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/big" {
			_, _ = w.Write(big)
			return
		}
		_, _ = w.Write([]byte("salam from the hidden .bnw service"))
	}))
	defer target.Close()
	targetAddr := strings.TrimPrefix(target.URL, "http://")

	_, svcID, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	cl := tn.newClient(t)
	svc, err := hidden.NewService(hidden.ServiceConfig{
		Identity: svcID,
		Client:   cl,
		Target:   targetAddr,
		NumIntro: 2,
		Logf:     func(string, ...any) {},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.Establish(); err != nil {
		t.Fatal(err)
	}
	addr := svc.Address()
	if !strings.HasSuffix(addr, ".bnw") {
		t.Fatalf("bad address %q", addr)
	}

	stop := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		_ = svc.Serve(stop)
	}()
	defer func() {
		close(stop)
		wg.Wait()
	}()

	d := &hidden.Dialer{Client: cl, Timeout: 15 * time.Second, Logf: func(string, ...any) {}}
	sess, err := d.Dial(addr)
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()

	hc := sess.HTTPClient(20 * time.Second)

	// Request 1: small response.
	resp, err := hc.Get("http://" + addr + "/hello")
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	if string(body) != "salam from the hidden .bnw service" {
		t.Fatalf("body=%q", body)
	}

	// Request 2: large response over a new stream on the same session.
	resp, err = hc.Get("http://" + addr + "/big")
	if err != nil {
		t.Fatal(err)
	}
	got, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != len(big) {
		t.Fatalf("got %d bytes, want %d", len(got), len(big))
	}
	if sha256.Sum256(got) != wantBig {
		t.Fatal("large payload checksum mismatch")
	}
}
