package main

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	ec "github.com/bsv-blockchain/go-sdk/primitives/ec"
	"github.com/bsv-blockchain/go-sdk/wallet"
	"github.com/bsv-blockchain/go-sdk/wallet/substrates"
)

// capture records what createAction was handed and the originator.
type capture struct {
	wallet.Interface
	beef   []byte
	origin string
}

func (c *capture) CreateAction(_ context.Context, a wallet.CreateActionArgs, o string) (*wallet.CreateActionResult, error) {
	c.beef, c.origin = a.InputBEEF, o
	return &wallet.CreateActionResult{Tx: []byte{1, 2, 3}}, nil
}

func newServer(t *testing.T) (*httptest.Server, *capture) {
	t.Helper()
	k, err := ec.NewPrivateKey()
	if err != nil {
		t.Fatal(err)
	}
	pw, err := wallet.NewCompletedProtoWallet(k)
	if err != nil {
		t.Fatal(err)
	}
	c := &capture{Interface: pw}
	s := httptest.NewServer(serveJSON(c))
	t.Cleanup(s.Close)
	return s, c
}

// The SDK's JSON client, the one bcommon's jsonwallet wraps, round-trips
// the calls the borg CLI makes.
func TestJSONRoundTrip(t *testing.T) {
	s, c := newServer(t)
	ctx := context.Background()
	j := substrates.NewHTTPWalletJSON("borg", s.URL, nil)

	id, err := j.GetPublicKey(ctx, wallet.GetPublicKeyArgs{IdentityKey: true})
	if err != nil || id.PublicKey == nil {
		t.Fatalf("getPublicKey: %v", err)
	}
	enc := wallet.EncryptionArgs{ProtocolID: wallet.Protocol{SecurityLevel: 2, Protocol: "borg drills"}, KeyID: "1", Counterparty: wallet.Counterparty{Type: wallet.CounterpartyTypeSelf}}
	sig, err := j.CreateSignature(ctx, wallet.CreateSignatureArgs{EncryptionArgs: enc, Data: []byte("hello")})
	if err != nil || sig.Signature == nil {
		t.Fatalf("createSignature: %v", err)
	}
	v, err := j.VerifySignature(ctx, wallet.VerifySignatureArgs{EncryptionArgs: enc, Data: []byte("hello"), Signature: sig.Signature})
	if err != nil || !v.Valid {
		t.Fatalf("verifySignature: %v %+v", err, v)
	}
	ct, err := j.Encrypt(ctx, wallet.EncryptArgs{EncryptionArgs: enc, Plaintext: []byte("secret")})
	if err != nil {
		t.Fatalf("encrypt: %v", err)
	}
	pt, err := j.Decrypt(ctx, wallet.DecryptArgs{EncryptionArgs: enc, Ciphertext: ct.Ciphertext})
	if err != nil || string(pt.Plaintext) != "secret" {
		t.Fatalf("decrypt: %v %q", err, pt.Plaintext)
	}
	res, err := j.CreateAction(ctx, wallet.CreateActionArgs{Description: "test action", InputBEEF: []byte{9, 8}})
	if err != nil || !bytes.Equal(res.Tx, []byte{1, 2, 3}) {
		t.Fatalf("createAction: %v", err)
	}
	if !bytes.Equal(c.beef, []byte{9, 8}) || c.origin != "borg" {
		t.Fatalf("createAction saw beef %v origin %q", c.beef, c.origin)
	}
}

// inputBEEF as an array of byte values, the form jsonwallet and the
// TypeScript clients send, and the originator from Origin alone.
func TestJSONBeefArrayAndOrigin(t *testing.T) {
	s, c := newServer(t)
	req, _ := http.NewRequest(http.MethodPost, s.URL+"/createAction", strings.NewReader(`{"description":"test action","inputBEEF":[1,2,255]}`))
	req.Header.Set("Origin", "http://bweb")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !bytes.Equal(c.beef, []byte{1, 2, 255}) || c.origin != "bweb" {
		t.Fatalf("status %d beef %v origin %q", resp.StatusCode, c.beef, c.origin)
	}
}

func TestJSONRefusals(t *testing.T) {
	s, _ := newServer(t)
	for _, tc := range []struct {
		method, path, body string
		want               int
	}{
		{http.MethodGet, "/getPublicKey", "", http.StatusMethodNotAllowed},
		{http.MethodPost, "/nope", "{}", http.StatusNotFound},
		{http.MethodPost, "/getPublicKey", "not json", http.StatusBadRequest},
		{http.MethodPost, "/decrypt", `{"protocolID":[2,"borg drills"],"keyID":"1","ciphertext":[1,2,3]}`, http.StatusBadRequest},
	} {
		req, _ := http.NewRequest(tc.method, s.URL+tc.path, strings.NewReader(tc.body))
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != tc.want {
			t.Errorf("%s %s: status %d, want %d", tc.method, tc.path, resp.StatusCode, tc.want)
		}
	}
}

func TestCheckLoopback(t *testing.T) {
	for addr, ok := range map[string]bool{"127.0.0.1:3321": true, "[::1]:3321": true, "localhost:3321": true, "0.0.0.0:3321": false, "192.0.2.1:3321": false, "3321": false} {
		if err := checkLoopback("json", addr); (err == nil) != ok {
			t.Errorf("%s: %v", addr, err)
		}
	}
}
