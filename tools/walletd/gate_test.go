package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	authhttp "github.com/bsv-blockchain/go-sdk/auth/clients/authhttp"
	ec "github.com/bsv-blockchain/go-sdk/primitives/ec"
	"github.com/bsv-blockchain/go-sdk/wallet"
	"github.com/bsv-blockchain/go-sdk/wallet/serializer"

	"github.com/lightwebinc/bcommon/homelock"
	"github.com/lightwebinc/bcommon/walletgate"
	"github.com/lightwebinc/bcommon/wirewallet"
)

const appOriginator = "svc-app"

// served counts the calls the application's originator makes of the
// wallet; the gate's own BRC-103 signing goes through the same wallet
// under another originator and is not counted.
type served struct {
	wallet.Interface
	n atomic.Int32
}

func (s *served) GetPublicKey(ctx context.Context, a wallet.GetPublicKeyArgs, o string) (*wallet.GetPublicKeyResult, error) {
	if o == appOriginator {
		s.n.Add(1)
	}
	return s.Interface.GetPublicKey(ctx, a, o)
}

type gateRig struct {
	base     string
	pin      string
	identity *ec.PublicKey
	wallet   *served
	dir      string
	allowed  *ec.PrivateKey
}

func newKey(t *testing.T) *ec.PrivateKey {
	t.Helper()
	k, err := ec.NewPrivateKey()
	if err != nil {
		t.Fatal(err)
	}
	return k
}

// startGate serves a gate in front of a wallet on loopback, with a policy
// that lets one caller key ask for the wallet's identity key.
func startGate(t *testing.T) *gateRig {
	t.Helper()
	wk := newKey(t)
	pw, err := wallet.NewCompletedProtoWallet(wk)
	if err != nil {
		t.Fatal(err)
	}
	w := &served{Interface: pw}
	dir := t.TempDir()
	allowed := newKey(t)
	policy, _ := json.Marshal(map[string]any{"callers": []map[string]any{{
		"key": hex.EncodeToString(allowed.PubKey().Compressed()), "name": "web-1",
		"allow": []string{"wallet:getPublicKey:identity"},
	}}})
	pp := filepath.Join(dir, "policy.json")
	if err := os.WriteFile(pp, policy, 0o600); err != nil {
		t.Fatal(err)
	}
	g, err := newGate(w, dir, pp, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = g.srv.ServeTLS(ln, "", "") }()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = g.srv.Shutdown(ctx)
		_ = g.log.Close()
	})
	return &gateRig{base: "https://" + ln.Addr().String(), pin: g.pin, identity: wk.PubKey(), wallet: w, dir: dir, allowed: allowed}
}

func (rg *gateRig) dial(t *testing.T, caller *ec.PrivateKey, identity *ec.PublicKey, pin string) wallet.Interface {
	t.Helper()
	w, err := wirewallet.DialAuth(appOriginator, wirewallet.AuthConfig{
		Base: rg.base, Pins: []string{pin}, Identity: identity, Caller: caller, Timeout: 10 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	return w
}

func (rg *gateRig) receipts(t *testing.T) []walletgate.Receipt {
	t.Helper()
	f, err := os.Open(filepath.Join(rg.dir, receiptsFile))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	var out []walletgate.Receipt
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		var r walletgate.Receipt
		if err := json.Unmarshal(sc.Bytes(), &r); err != nil {
			t.Fatal(err)
		}
		out = append(out, r)
	}
	return out
}

func identityOf(ctx context.Context, w wallet.Interface) (*ec.PublicKey, error) {
	res, err := w.GetPublicKey(ctx, wallet.GetPublicKeyArgs{IdentityKey: true}, appOriginator)
	if err != nil {
		return nil, err
	}
	return res.PublicKey, nil
}

func TestGateAnswersAnAllowedCaller(t *testing.T) {
	rg := startGate(t)
	w := rg.dial(t, rg.allowed, rg.identity, rg.pin)
	for i := 0; i < 2; i++ { // the second call reuses the session
		id, err := identityOf(context.Background(), w)
		if err != nil {
			t.Fatalf("call %d: %v", i, err)
		}
		if !id.IsEqual(rg.identity) {
			t.Fatal("the answer is not the wallet's identity key")
		}
	}
	rs := rg.receipts(t)
	if len(rs) != 4 || !rs[0].Allow || rs[0].Caller != hex.EncodeToString(rg.allowed.PubKey().Compressed()) ||
		rs[0].Originator != appOriginator || rs[1].Event != walletgate.EventDone || rs[1].OK == nil || !*rs[1].OK {
		t.Fatalf("receipts: %+v", rs)
	}
}

func TestGateRefusesACallerNotInPolicy(t *testing.T) {
	rg := startGate(t)
	stranger := newKey(t)
	_, err := identityOf(context.Background(), rg.dial(t, stranger, rg.identity, rg.pin))
	if !errors.Is(err, wirewallet.ErrRefused) {
		t.Fatalf("a caller the policy does not name: %v", err)
	}
	if rg.wallet.n.Load() != 0 {
		t.Fatal("the refused call reached the wallet")
	}
	rs := rg.receipts(t)
	if len(rs) != 1 || rs[0].Allow || rs[0].Caller != hex.EncodeToString(stranger.PubKey().Compressed()) ||
		!strings.Contains(rs[0].Reason, walletgate.ReasonNotGranted) {
		t.Fatalf("receipts: %+v", rs)
	}
}

// pinnedClient speaks TLS to the gate with its pin and nothing else.
func pinnedClient(t *testing.T, pin string, rt func(http.RoundTripper) http.RoundTripper) *http.Client {
	t.Helper()
	tc, err := wirewallet.ClientTLS([]string{pin})
	if err != nil {
		t.Fatal(err)
	}
	var tr http.RoundTripper = &http.Transport{TLSClientConfig: tc}
	if rt != nil {
		tr = rt(tr)
	}
	return &http.Client{Timeout: 10 * time.Second, Transport: tr}
}

func identityParams(t *testing.T) []byte {
	t.Helper()
	b, err := serializer.SerializeGetPublicKeyArgs(&wallet.GetPublicKeyArgs{IdentityKey: true})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestGateRefusesAnUnauthenticatedRemoteCaller(t *testing.T) {
	rg := startGate(t)
	req, _ := http.NewRequest(http.MethodPost, rg.base+"/getPublicKey", bytes.NewReader(identityParams(t)))
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set(wirewallet.HeaderOriginator, appOriginator)
	resp, err := pinnedClient(t, rg.pin, nil).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized || rg.wallet.n.Load() != 0 {
		t.Fatalf("status %d, wallet calls %d", resp.StatusCode, rg.wallet.n.Load())
	}
	rs := rg.receipts(t)
	if len(rs) != 1 || rs[0].Allow || rs[0].Reason != walletgate.ReasonUnauthenticated {
		t.Fatalf("receipts: %+v", rs)
	}
}

// recorder keeps the general (non-handshake) requests a client sends.
type recorder struct {
	next http.RoundTripper
	mu   sync.Mutex
	reqs []recorded
}

type recorded struct {
	url    string
	header http.Header
	body   []byte
}

func (r *recorder) RoundTrip(req *http.Request) (*http.Response, error) {
	if !strings.HasSuffix(req.URL.Path, "/.well-known/auth") {
		var body []byte
		if req.Body != nil {
			body, _ = io.ReadAll(req.Body)
			_ = req.Body.Close()
			req.Body = io.NopCloser(bytes.NewReader(body))
		}
		r.mu.Lock()
		r.reqs = append(r.reqs, recorded{req.URL.String(), req.Header.Clone(), body})
		r.mu.Unlock()
	}
	return r.next.RoundTrip(req)
}

func TestGateRefusesAReplayedRequest(t *testing.T) {
	rg := startGate(t)
	rec := &recorder{}
	hc := pinnedClient(t, rg.pin, func(next http.RoundTripper) http.RoundTripper { rec.next = next; return rec })
	cw, err := wallet.NewCompletedProtoWallet(rg.allowed)
	if err != nil {
		t.Fatal(err)
	}
	af := authhttp.New(cw, authhttp.WithHttpClient(hc), authhttp.WithoutLogging())
	resp, err := af.Fetch(context.Background(), rg.base+"/getPublicKey", &authhttp.SimplifiedFetchRequestOptions{
		Method:  http.MethodPost,
		Headers: map[string]string{"content-type": "application/octet-stream", wirewallet.HeaderOriginator: appOriginator},
		Body:    identityParams(t),
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || rg.wallet.n.Load() != 1 || len(rec.reqs) != 1 {
		t.Fatalf("the first request: status %d, wallet calls %d, recorded %d", resp.StatusCode, rg.wallet.n.Load(), len(rec.reqs))
	}
	before := len(rg.receipts(t))

	// The same signed request, sent again byte for byte.
	orig := rec.reqs[0]
	req, _ := http.NewRequest(http.MethodPost, orig.url, bytes.NewReader(orig.body))
	req.Header = orig.header.Clone()
	again, err := pinnedClient(t, rg.pin, nil).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = again.Body.Close()
	if again.StatusCode == http.StatusOK || rg.wallet.n.Load() != 1 {
		t.Fatalf("the replay: status %d, wallet calls %d", again.StatusCode, rg.wallet.n.Load())
	}
	for _, r := range rg.receipts(t)[before:] {
		if r.Allow {
			t.Fatalf("the replay was allowed: %+v", r)
		}
	}
}

func TestGateClientRefusesTheWrongWallet(t *testing.T) {
	rg := startGate(t)
	// The gate's TLS key is pinned, but the wallet behind it is not the one
	// the client names: the handshake is refused before any request.
	_, err := identityOf(context.Background(), rg.dial(t, rg.allowed, newKey(t).PubKey(), rg.pin))
	if err == nil {
		t.Fatal("an answer from another wallet was taken")
	}
	// A TLS key that is not pinned.
	other := startGate(t)
	_, err = identityOf(context.Background(), rg.dial(t, rg.allowed, rg.identity, other.pin))
	if err == nil {
		t.Fatal("a gate with a key not pinned was answered")
	}
	if rg.wallet.n.Load() != 0 || len(rg.receipts(t)) != 0 {
		t.Fatalf("a request was sent: wallet calls %d, receipts %d", rg.wallet.n.Load(), len(rg.receipts(t)))
	}
}

func TestGateNeedsAPolicy(t *testing.T) {
	pw, _ := wallet.NewCompletedProtoWallet(newKey(t))
	if _, err := newGate(pw, t.TempDir(), "", slog.Default()); err == nil {
		t.Fatal("a gate with no policy")
	}
}

func TestHomeIsLocked(t *testing.T) {
	dir := t.TempDir()
	unlock, err := homelock.Lock(context.Background(), dir, homelock.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	err = run(options{dir: dir, listen: "127.0.0.1:0", network: "tstn", arcade: "http://127.0.0.1:1"})
	if !errors.Is(err, homelock.ErrInUse) {
		t.Fatalf("a second walletd on one home: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "key.hex")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("the second walletd made a key in a home it does not hold")
	}
}
