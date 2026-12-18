package main

import (
	"bytes"
	"context"
	"io"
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
	return start(t, func(port string) http.Handler { return serveJSON(c, port) }), c
}

// start serves the handler h(port) makes on a loopback port.
func start(t *testing.T, h func(port string) http.Handler) *httptest.Server {
	t.Helper()
	s := httptest.NewUnstartedServer(nil)
	s.Config.Handler = h(portOf(s.Listener.Addr().String()))
	s.Start()
	t.Cleanup(s.Close)
	return s
}

func post(t *testing.T, url, body string, hdr map[string]string) int {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPost, url, strings.NewReader(body))
	for k, v := range hdr {
		if k == "Host" {
			req.Host = v
		} else {
			req.Header.Set(k, v)
		}
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	return resp.StatusCode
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
	req.Header.Set("Content-Type", "application/json")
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
		req.Header.Set("Content-Type", "application/json")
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

// What a web page can send is refused before the wallet sees it, on both
// faces: a cross-site fetch, a simple (text/plain or form) POST that needs
// no preflight, a preflight, and a rebound host name.
func TestBrowserRefused(t *testing.T) {
	s, c := newServer(t)
	wire := start(t, func(port string) http.Handler { return serve(c, port) })
	beef := `{"description":"test action","inputBEEF":[7]}`
	for _, tc := range []struct {
		name string
		base string
		ct   string
		hdr  map[string]string
		want int
	}{
		{"json text/plain", s.URL, "", map[string]string{"Content-Type": "text/plain"}, http.StatusUnsupportedMediaType},
		{"json form", s.URL, "", map[string]string{"Content-Type": "application/x-www-form-urlencoded"}, http.StatusUnsupportedMediaType},
		{"json cross-site", s.URL, "application/json", map[string]string{"Sec-Fetch-Site": "cross-site"}, http.StatusForbidden},
		{"json same-site", s.URL, "application/json", map[string]string{"Sec-Fetch-Site": "same-site"}, http.StatusForbidden},
		{"json rebound host", s.URL, "application/json", map[string]string{"Host": "evil.example:" + portOf(s.Listener.Addr().String())}, http.StatusMisdirectedRequest},
		{"json other port", s.URL, "application/json", map[string]string{"Host": "127.0.0.1:1"}, http.StatusMisdirectedRequest},
		{"wire text/plain", wire.URL, "", map[string]string{"Content-Type": "text/plain", "Origin": "https://evil.example"}, http.StatusUnsupportedMediaType},
		{"wire cross-site", wire.URL, "application/octet-stream", map[string]string{"Sec-Fetch-Site": "cross-site"}, http.StatusForbidden},
		{"wire rebound host", wire.URL, "application/octet-stream", map[string]string{"Host": "evil.example:" + portOf(wire.Listener.Addr().String())}, http.StatusMisdirectedRequest},
	} {
		c.beef = nil
		hdr := map[string]string{}
		if tc.ct != "" {
			hdr["Content-Type"] = tc.ct
		}
		for k, v := range tc.hdr {
			hdr[k] = v
		}
		if got := post(t, tc.base+"/createAction", beef, hdr); got != tc.want {
			t.Errorf("%s: status %d, want %d", tc.name, got, tc.want)
		}
		if c.beef != nil {
			t.Errorf("%s: the wallet was called", tc.name)
		}
	}
	// A preflight is never answered with CORS permission.
	req, _ := http.NewRequest(http.MethodOptions, s.URL+"/createAction", nil)
	req.Header.Set("Origin", "https://evil.example")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode == http.StatusOK || resp.Header.Get("Access-Control-Allow-Origin") != "" {
		t.Errorf("preflight: %d %q", resp.StatusCode, resp.Header.Get("Access-Control-Allow-Origin"))
	}
	// localhost and the Go clients' Origin pass.
	if got := post(t, s.URL+"/getVersion", "{}", map[string]string{"Content-Type": "application/json", "Origin": "http://borg", "Host": "localhost:" + portOf(s.Listener.Addr().String())}); got != http.StatusOK {
		t.Errorf("localhost: %d", got)
	}
}

// Bodies are bounded per call, and a wallet error reaches the client as
// generic text only.
func TestBoundsAndGenericErrors(t *testing.T) {
	s, _ := newServer(t)
	big := `{"data":"` + strings.Repeat("A", maxCall) + `"}`
	if got := post(t, s.URL+"/createSignature", big, map[string]string{"Content-Type": "application/json"}); got != http.StatusRequestEntityTooLarge {
		t.Errorf("1 MiB createSignature: %d", got)
	}
	if got := post(t, s.URL+"/createAction", `{"description":"test action","inputBEEF":"`+strings.Repeat("A", maxCall)+`"}`, map[string]string{"Content-Type": "application/json"}); got != http.StatusOK {
		t.Errorf("1 MiB createAction: %d", got)
	}
	req, _ := http.NewRequest(http.MethodPost, s.URL+"/decrypt", strings.NewReader(`{"protocolID":[2,"borg drills"],"keyID":"1","ciphertext":[1,2,3]}`))
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if !strings.Contains(string(body), "the wallet refused the call") || strings.Contains(string(body), "decrypt") {
		t.Errorf("error body %s", body)
	}
}
