package cryptoutil

import (
	"bytes"
	"testing"
)

func TestHandshakeDerivesSameKeys(t *testing.T) {
	client, err := GenerateX25519()
	if err != nil {
		t.Fatal(err)
	}
	relay, err := GenerateX25519()
	if err != nil {
		t.Fatal(err)
	}

	ck, err := DeriveSessionKeys(client, relay.PublicKey().Bytes(), true)
	if err != nil {
		t.Fatal(err)
	}
	rk, err := DeriveSessionKeys(relay, client.PublicKey().Bytes(), false)
	if err != nil {
		t.Fatal(err)
	}

	if !bytes.Equal(ck.Forward, rk.Forward) || !bytes.Equal(ck.Backward, rk.Backward) {
		t.Fatal("forward/backward keys differ between client and relay")
	}
	if ck.Forward[0] == ck.Backward[0] && bytes.Equal(ck.Forward, ck.Backward) {
		t.Fatal("forward and backward keys must be distinct")
	}
	if !AuthEqual(ck.Auth, rk.Auth) {
		t.Fatal("auth values differ")
	}
}
