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
	"net/http/httptest"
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
	gate     *gate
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
	g, err := newGate(w, wk.PubKey(), dir, gateSettings{policy: pp, callTimeout: 10 * time.Second}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = g.srv.ServeTLS(&perIP{Listener: ln, max: maxConnsPerIP, n: map[string]int{}}, "", "") }()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = g.srv.Shutdown(ctx)
		g.drain(2 * time.Second)
		_ = g.log.Close()
	})
	return &gateRig{base: "https://" + ln.Addr().String(), pin: g.pin, identity: wk.PubKey(), wallet: w, dir: dir, allowed: allowed, gate: g}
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
	// A caller the policy does not name writes no line of its own: it is
	// counted, and the count written on the next flush.
	if n := len(rg.receipts(t)); n != 0 {
		t.Fatalf("%d lines for a caller not in the policy", n)
	}
	rg.gate.housekeep(time.Now())
	rs := rg.receipts(t)
	if len(rs) != 1 || rs[0].Event != walletgate.EventRefusals || rs[0].Counts[walletgate.ReasonUnknownCaller] == 0 ||
		rs[0].Prefixes[hex.EncodeToString(stranger.PubKey().Compressed())[:walletgate.PrefixLen]] == 0 {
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
	if n := len(rg.receipts(t)); n != 0 {
		t.Fatalf("%d lines for an unauthenticated request", n)
	}
	rg.gate.housekeep(time.Now())
	rs := rg.receipts(t)
	if len(rs) != 1 || rs[0].Event != walletgate.EventRefusals || rs[0].Counts[walletgate.ReasonUnauthenticated] != 1 {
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
	if _, err := newGate(pw, nil, t.TempDir(), gateSettings{}, slog.Default()); err == nil {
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

func TestGateBoundsTheBodyByPath(t *testing.T) {
	gt := &gate{}
	h := gt.bounded(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if _, err := io.ReadAll(r.Body); err != nil {
			http.Error(rw, err.Error(), http.StatusRequestEntityTooLarge)
		}
	}))
	post := func(path string, n int) int {
		req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(make([]byte, n)))
		rw := httptest.NewRecorder()
		h.ServeHTTP(rw, req)
		return rw.Code
	}
	over := walletgate.MaxParams + bodyHeadroom + 1
	if c := post("/getPublicKey", over); c != http.StatusRequestEntityTooLarge {
		t.Fatalf("a call over 1 MiB: %d", c)
	}
	if c := post("/.well-known/auth", over); c != http.StatusRequestEntityTooLarge {
		t.Fatalf("a handshake over 1 MiB: %d", c)
	}
	if c := post("/createAction", over); c != http.StatusOK {
		t.Fatalf("an action over 1 MiB: %d", c)
	}
}

func TestGateCapsConnectionsPerAddress(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	l := &perIP{Listener: ln, max: 2, n: map[string]int{}}
	defer func() { _ = l.Close() }()
	accepted := make(chan net.Conn, 4)
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			accepted <- c
		}
	}()
	var conns []net.Conn
	for i := 0; i < 3; i++ {
		c, err := net.Dial("tcp", ln.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		conns = append(conns, c)
	}
	got := []net.Conn{<-accepted, <-accepted}
	// The third is closed by the listener.
	_ = conns[2].SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err := conns[2].Read(make([]byte, 1)); err == nil {
		t.Fatal("a third connection from one address was served")
	}
	// One closed makes room for another.
	_ = got[0].Close()
	c, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	select {
	case a := <-accepted:
		_ = a.Close()
	case <-time.After(2 * time.Second):
		t.Fatal("no room after a connection closed")
	}
	for _, c := range append(conns, c, got[1]) {
		_ = c.Close()
	}
}

func TestGateRollsTheReceiptLogOver(t *testing.T) {
	rg := startGate(t)
	if _, err := identityOf(context.Background(), rg.dial(t, rg.allowed, rg.identity, rg.pin)); err != nil {
		t.Fatal(err)
	}
	rg.gate.set.receiptsRoll = 1
	rg.gate.housekeep(time.Now())
	old, _ := filepath.Glob(filepath.Join(rg.dir, receiptsFile+".*"))
	if len(old) != 1 {
		t.Fatalf("rolled files: %v", old)
	}
	rs := rg.receipts(t)
	if len(rs) != 1 || rs[0].Event != walletgate.EventCheckpoint {
		t.Fatalf("the new log: %+v", rs)
	}
	a, _ := os.ReadFile(old[0])
	b, _ := os.ReadFile(filepath.Join(rg.dir, receiptsFile))
	if _, err := walletgate.VerifyLog(bytes.NewReader(append(a, b...))); err != nil {
		t.Fatalf("the chain across files: %v", err)
	}
}

func TestRootKeyMustBePrivate(t *testing.T) {
	p := filepath.Join(t.TempDir(), "key.hex")
	k, err := loadOrCreateKey(p)
	if err != nil || len(k) != 64 {
		t.Fatalf("a new key: %v", err)
	}
	if err := os.Chmod(p, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := loadOrCreateKey(p); err == nil {
		t.Fatal("a root key others can read was used")
	}
}
