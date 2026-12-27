package protocol

import (
	"bytes"
	"crypto/rand"
	"testing"
)

func randKey(t *testing.T) []byte {
	t.Helper()
	k := make([]byte, 32)
	if _, err := rand.Read(k); err != nil {
		t.Fatal(err)
	}
	return k
}

func TestRelayMessageRoundTrip(t *testing.T) {
	msg := &RelayMsg{Command: RelayData, StreamID: 42, Data: []byte("salam 3alam")}
	enc, err := msg.Encode()
	if err != nil {
		t.Fatal(err)
	}
	if len(enc) != RelayMessageSize {
		t.Fatalf("encoded size = %d, want %d", len(enc), RelayMessageSize)
	}
	dec, err := DecodeRelayMsg(enc)
	if err != nil {
		t.Fatal(err)
	}
	if dec.Command != msg.Command || dec.StreamID != msg.StreamID || !bytes.Equal(dec.Data, msg.Data) {
		t.Fatalf("decoded mismatch: %+v", dec)
	}
	if _, err := (&RelayMsg{Command: RelayData, Data: make([]byte, RelayMaxData+1)}).Encode(); err == nil {
		t.Fatal("expected error for oversized relay data")
	}
}

func TestOnionThreeLayers(t *testing.T) {
	seal := make([]*Layer, MaxHops)
	open := make([]*Layer, MaxHops)
	for i := range seal {
		k := randKey(t)
		l1, err := NewLayer(k)
		if err != nil {
			t.Fatal(err)
		}
		l2, err := NewLayer(k)
		if err != nil {
			t.Fatal(err)
		}
		seal[i], open[i] = l1, l2
	}

	msg, _ := (&RelayMsg{Command: RelayData, StreamID: 7, Data: []byte("hello from inside")}).Encode()
	cur := SealForwardLayer(seal[2], true, msg)
	cur = SealForwardLayer(seal[1], false, cur)
	cur = SealForwardLayer(seal[0], false, cur)
	if len(cur) != MaxCellPayload {
		t.Fatalf("layered size = %d, want %d", len(cur), MaxCellPayload)
	}

	cur2 := cur
	for i := 0; i < MaxHops; i++ {
		final, inner, err := OpenForwardLayer(open[i], cur2)
		if err != nil {
			t.Fatalf("hop %d: %v", i, err)
		}
		wantFinal := i == MaxHops-1
		if final != wantFinal {
			t.Fatalf("hop %d: final=%v want %v", i, final, wantFinal)
		}
		cur2 = inner
	}
	dec, err := DecodeRelayMsg(cur2)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(dec.Data, []byte("hello from inside")) || dec.StreamID != 7 {
		t.Fatalf("bad decoded message: %+v", dec)
	}

	// Wrong key must fail authentication.
	wrong, _ := NewLayer(randKey(t))
	if _, _, err := OpenForwardLayer(wrong, cur); err == nil {
		t.Fatal("expected decryption failure with wrong key")
	}
}
