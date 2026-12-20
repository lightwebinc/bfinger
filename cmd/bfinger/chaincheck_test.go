package main

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bsv-blockchain/go-sdk/chainhash"
	ec "github.com/bsv-blockchain/go-sdk/primitives/ec"
	"github.com/bsv-blockchain/go-sdk/script"
	"github.com/bsv-blockchain/go-sdk/transaction"
	"github.com/bsv-blockchain/go-sdk/transaction/template/p2pkh"

	"github.com/lightwebinc/bcommon/nodeapi"
	"github.com/lightwebinc/bcommon/resolve"
	"github.com/lightwebinc/bcommon/testchain"
	"github.com/lightwebinc/bfinger/internal/config"
	"github.com/lightwebinc/bfinger/internal/reader/verify"
)

// The kill check and the certificate's revocation ask only a node of the
// reader's own: the asset key and the asset: entries of the chain view
// that answer spends, never a public index.
func TestOwnSpendsAreNodesOnly(t *testing.T) {
	cases := []struct {
		asset, chain string
		want         []string
	}{
		{"", "", nil},
		{"", "woc:main", nil},
		{"", "woc:test,proof=asset:http://p.example", nil},
		{"http://a.example/", "", []string{"http://a.example"}},
		{"http://a.example", "woc:main,asset:http://a.example/,spend=asset:http://b.example, tx=asset:http://c.example",
			[]string{"http://a.example", "http://b.example"}},
	}
	for _, c := range cases {
		g := &global{cfg: config.Config{Asset: c.asset, Chain: c.chain}}
		var got []string
		for _, s := range g.ownSpends() {
			a, ok := s.(*nodeapi.Asset)
			if !ok {
				t.Fatalf("%+v: a source that is not a node: %T", c, s)
			}
			got = append(got, a.Base)
		}
		if strings.Join(got, " ") != strings.Join(c.want, " ") {
			t.Errorf("asset %q chain %q: %v, want %v", c.asset, c.chain, got, c.want)
		}
	}
}

// killRig is a regtest chain with a mature coinbase standing for a
// funding tree, the key that spends it, and the chain's asset API.
type killRig struct {
	chain   *testchain.Chain
	node    *nodeapi.Asset
	funding string
	key     *ec.PrivateKey
	addr    string
}

func newKillRig(t *testing.T) *killRig {
	t.Helper()
	chain := testchain.New(200)
	srv := httptest.NewServer(chain)
	t.Cleanup(srv.Close)
	k, err := ec.NewPrivateKey()
	if err != nil {
		t.Fatal(err)
	}
	addr, err := script.NewAddressFromPublicKey(k.PubKey(), false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := chain.Generate(1, addr.AddressString); err != nil {
		t.Fatal(err)
	}
	funding := chain.Txids()[0]
	if _, err := chain.Generate(testchain.Maturity, addr.AddressString); err != nil {
		t.Fatal(err)
	}
	return &killRig{chain: chain, node: &nodeapi.Asset{Base: srv.URL}, funding: funding, key: k, addr: addr.AddressString}
}

// sweep spends the funding output, as the owner's kill does, and mines it
// unless hold.
func (r *killRig) sweep(t *testing.T, hold bool) string {
	t.Helper()
	src := r.chain.Tx(r.funding)
	tx := transaction.NewTransaction()
	un, err := p2pkh.Unlock(r.key, nil)
	if err != nil {
		t.Fatal(err)
	}
	tx.AddInputFromTx(src, 0, un)
	a, _ := script.NewAddressFromString(r.addr)
	lock, _ := p2pkh.Lock(a)
	tx.AddOutput(&transaction.TransactionOutput{Satoshis: src.Outputs[0].Satoshis - 1000, LockingScript: lock})
	if err := tx.Sign(); err != nil {
		t.Fatal(err)
	}
	r.chain.SetHold(hold)
	if err := r.chain.Send(tx); err != nil {
		t.Fatal(err)
	}
	if !hold {
		if _, err := r.chain.Generate(1, r.addr); err != nil {
			t.Fatal(err)
		}
	}
	return tx.TxID().String()
}

// carrierOf is a carrier's shape for the check: one input, spending vout 0
// of funding.
func carrierOf(t *testing.T, funding string) *transaction.Transaction {
	t.Helper()
	h, err := chainhash.NewHashFromHex(funding)
	if err != nil {
		t.Fatal(err)
	}
	tx := transaction.NewTransaction()
	tx.AddInput(&transaction.TransactionInput{SourceTXID: h, SourceTxOutIndex: 0, SequenceNumber: 0})
	tx.LockTime = 4102444800
	return tx
}

// forged serves another transaction's proof for every txid asked.
type forged struct {
	*nodeapi.Asset
	proofOf string
}

func (f forged) Proof(ctx context.Context, _ string) (*transaction.MerklePath, uint32, error) {
	return f.Asset.Proof(ctx, f.proofOf)
}

func TestCheckKill(t *testing.T) {
	ctx := context.Background()

	t.Run("unspent", func(t *testing.T) {
		r := newKillRig(t)
		v, err := checkKill(ctx, []ownSource{r.node}, r.chain, carrierOf(t, r.funding))
		if err != nil || v.Killed || v.Spender != "" || !strings.Contains(v.Detail, "unspent") {
			t.Fatalf("%+v %v", v, err)
		}
	})
	t.Run("swept and mined", func(t *testing.T) {
		r := newKillRig(t)
		sweep := r.sweep(t, false)
		v, err := checkKill(ctx, []ownSource{r.node}, r.chain, carrierOf(t, r.funding))
		if err != nil || !v.Killed || v.Spender != sweep || !strings.Contains(v.Detail, "swept by "+sweep) {
			t.Fatalf("%+v %v", v, err)
		}
	})
	t.Run("spent by the carrier itself", func(t *testing.T) {
		r := newKillRig(t)
		c := carrierOf(t, r.funding)
		r.chain.SpendElsewhere(r.funding, 0, c.TxID().String())
		v, err := checkKill(ctx, []ownSource{r.node}, r.chain, c)
		if err != nil || v.Killed {
			t.Fatalf("%+v %v", v, err)
		}
	})
	t.Run("spent, not mined", func(t *testing.T) {
		r := newKillRig(t)
		r.sweep(t, true)
		v, err := checkKill(ctx, []ownSource{r.node}, r.chain, carrierOf(t, r.funding))
		if err != nil || v.Killed || !v.Pending || !strings.Contains(v.Detail, "not final") {
			t.Fatalf("%+v %v", v, err)
		}
	})
	t.Run("a named spender that does not spend it", func(t *testing.T) {
		r := newKillRig(t)
		other := ""
		for _, id := range r.chain.Txids() {
			if id != r.funding {
				other = id
				break
			}
		}
		r.chain.SpendElsewhere(r.funding, 0, other) // a mined coinbase
		v, err := checkKill(ctx, []ownSource{r.node}, r.chain, carrierOf(t, r.funding))
		if err == nil || v.Killed || !strings.Contains(err.Error(), "does not spend it") {
			t.Fatalf("%+v %v", v, err)
		}
		r.chain.SpendElsewhere(r.funding, 0, strings.Repeat("ab", 32)) // unknown to the node
		if _, err := checkKill(ctx, []ownSource{r.node}, r.chain, carrierOf(t, r.funding)); err == nil || !strings.Contains(err.Error(), "could not be fetched") {
			t.Fatalf("%v", err)
		}
	})
	t.Run("one node down, another names the sweep", func(t *testing.T) {
		r := newKillRig(t)
		r.sweep(t, false)
		down := &nodeapi.Asset{Base: "http://127.0.0.1:1"}
		v, err := checkKill(ctx, []ownSource{down, r.node}, r.chain, carrierOf(t, r.funding))
		if err != nil || !v.Killed {
			t.Fatalf("%+v %v", v, err)
		}
	})
	t.Run("no node answers", func(t *testing.T) {
		r := newKillRig(t)
		down := &nodeapi.Asset{Base: "http://127.0.0.1:1"}
		if _, err := checkKill(ctx, []ownSource{down}, r.chain, carrierOf(t, r.funding)); err == nil || !strings.Contains(err.Error(), "no node could answer") {
			t.Fatalf("%v", err)
		}
		if _, err := checkKill(ctx, nil, r.chain, carrierOf(t, r.funding)); err == nil || !strings.Contains(err.Error(), "no node of your own") {
			t.Fatalf("%v", err)
		}
	})
	t.Run("a forged proof", func(t *testing.T) {
		// The sweep is real; the proof served for it is another mined
		// transaction's, which the reader's headers hold.
		r := newKillRig(t)
		r.sweep(t, false)
		f := forged{Asset: r.node, proofOf: r.funding}
		v, err := checkKill(ctx, []ownSource{f}, r.chain, carrierOf(t, r.funding))
		if !errors.Is(err, nodeapi.ErrProofRefused) || v.Killed {
			t.Fatalf("%+v %v", v, err)
		}
	})
}

// -kill-check with no node of the reader's own is a usage error before
// anything is asked.
func TestKillCheckNeedsANode(t *testing.T) {
	g := &global{cfg: config.Config{HeaderURL: "http://127.0.0.1:1", Chain: "woc:main"}, killCheck: true}
	_, err := resolveAndVerify(context.Background(), g, strings.Repeat("02", 33), nil)
	var ee *exitError
	if !errors.As(err, &ee) || ee.code != 2 || !strings.Contains(err.Error(), "-kill-check") {
		t.Fatalf("%v", err)
	}
}

// End to end: a host that keeps serving a killed identity is caught by a
// reader that asks its own node, and only by one that asks.
func TestKillCheckCatchesAHostThatIgnoresTheKill(t *testing.T) {
	e := newE2EHome(t)
	e.must("create", "alice@example.com", "-set", "status=here", "-yes")

	code, lr := e.lookupJSON("-kill-check")
	if code != 0 || lr.Code != verify.Verified || !hasStep(lr, "kill", true, "unspent") {
		t.Fatalf("before the kill: exit %d %+v\n%s", code, lr, e.stderr)
	}

	e.must("kill", "-confirm", "KILL", "-yes")
	e.host.mu.Lock()
	clear(e.host.killed) // the host forgets the kill and serves on
	e.host.mu.Unlock()

	code, lr = e.lookupJSON()
	if code != 0 || lr.Code != verify.Verified {
		t.Fatalf("without the check: exit %d %+v", code, lr)
	}
	code, lr = e.lookupJSON("-kill-check")
	if code != 1 || lr.Code != verify.RefusedKilled || !strings.Contains(lr.Reason, "swept by") || lr.Stores != nil ||
		lr.Body != nil || lr.Successor != "" || lr.Refs != nil || lr.Seq != 0 || lr.Kind != "" {
		t.Fatalf("with the check: exit %d %+v", code, lr)
	}
}

func hasStep(lr *lookupResult, name string, ok bool, detail string) bool {
	for _, s := range lr.Steps {
		if s.Name == name && s.OK == ok && strings.Contains(s.Detail, detail) {
			return true
		}
	}
	return false
}

// A certificate is checked only where the domain declares a certifier; a
// served certificate that fails is refused; none served is reported, not
// refused, while no certificates are issued.
func TestCheckCertificateStates(t *testing.T) {
	ctx := context.Background()
	g := &global{spends: []ownSource{}}
	h := &resolve.Handle{}
	trust := &resolve.Manifest{Trust: &resolve.Trust{PublicKey: strings.Repeat("02", 33)}}

	if st, err := g.checkCertificate(ctx, h, &resolve.Manifest{}); st != certNone || err != nil {
		t.Fatalf("no certifier: %q %v", st, err)
	}
	if st, err := g.checkCertificate(ctx, h, trust); st != certAbsent || err != nil {
		t.Fatalf("no certificate: %q %v", st, err)
	}
	h.Certificate = json.RawMessage(`null`)
	if st, err := g.checkCertificate(ctx, h, trust); st != certAbsent || err != nil {
		t.Fatalf("null certificate: %q %v", st, err)
	}
	h.Certificate = json.RawMessage(`{"type":"x"}`)
	if _, err := g.checkCertificate(ctx, h, trust); !errors.Is(err, resolve.ErrCertificate) {
		t.Fatalf("a bad certificate: %v", err)
	}
}

// BRC-169 Appendix A.3's handle certificate, deggen@lkup.net, exactly as
// the BRC prints it (bcommon resolve's test vector).
const (
	brc169Certifier = "0371f0ec5992a9d38e09fe528e367890969c66eaebdb01b4d35a2fc0d61251b3f9"
	brc169Subject   = "0359c5f3bfe249f6c0ca99d0e9cc1517da51a511f3d04f18e47a5d7ae55f04008c"
	brc169Cert      = `{"type":"XgCFdUfxEcI+3xtDjsIuSAjMl5EwzCUjsQc45ds1lC8=","serialNumber":"JMNxKTvlkhOO88EJZRgnpTKL78dC1XwxQ9REUysjy08=","subject":"0359c5f3bfe249f6c0ca99d0e9cc1517da51a511f3d04f18e47a5d7ae55f04008c","certifier":"0371f0ec5992a9d38e09fe528e367890969c66eaebdb01b4d35a2fc0d61251b3f9","revocationOutpoint":{"txid":"2b09f724127b5213ead87842deade00ef6cb1a834c951d1612e162f5891fb3cb","vout":0},"fields":{"domain":"bGt1cC5uZXQ=","handle":"ZGVnZ2Vu"},"signature":"30450221008becb25058954be7cf6f8c46d3a0411a85a9aed55ef90466651fc75374e2bdcf02205a232796a1c2dd0bd7096428a5e6fb766eee404f441a93a261986486ba3b553c"}`
)

// fixedSpend is a node with one answer for every outpoint. The
// certificate check asks spends only: the proof and transaction methods
// are ownSource's, and answer nothing.
type fixedSpend struct {
	by  string
	err error
}

func (f fixedSpend) Spender(context.Context, string, uint32) (string, error) { return f.by, f.err }
func (fixedSpend) Proof(context.Context, string) (*transaction.MerklePath, uint32, error) {
	return nil, 0, errors.New("not asked")
}
func (fixedSpend) TxRaw(context.Context, string) ([]byte, error) { return nil, errors.New("not asked") }

func TestCheckCertificateRevocation(t *testing.T) {
	ctx := context.Background()
	m := &resolve.Manifest{Trust: &resolve.Trust{PublicKey: brc169Certifier}}
	handle := func() *resolve.Handle {
		var k [33]byte
		b, _ := hex.DecodeString(brc169Subject)
		copy(k[:], b)
		return &resolve.Handle{Acct: resolve.Acct{Handle: "deggen", Domain: "lkup.net"}, IdentityKey: k, Certificate: json.RawMessage(brc169Cert), TTL: 3600}
	}
	cases := []struct {
		spends []ownSource
		want   string
		err    error
	}{
		{[]ownSource{}, certSigned, nil},
		{[]ownSource{fixedSpend{err: errors.New("down")}}, certSigned, nil},
		{[]ownSource{fixedSpend{}}, certChecked, nil},
		{[]ownSource{fixedSpend{err: errors.New("down")}, fixedSpend{}}, certChecked, nil},
		{[]ownSource{fixedSpend{}, fixedSpend{by: strings.Repeat("cd", 32)}}, "", resolve.ErrCertificateRevoked},
	}
	for i, c := range cases {
		g := &global{spends: c.spends}
		st, err := g.checkCertificate(ctx, handle(), m)
		if st != c.want || (c.err == nil) != (err == nil) || (c.err != nil && !errors.Is(err, c.err)) {
			t.Errorf("case %d: %q %v, want %q %v", i, st, err, c.want, c.err)
		}
	}
	// Another subject: the certificate binds someone else.
	h := handle()
	h.IdentityKey[1] ^= 1
	if _, err := (&global{spends: []ownSource{fixedSpend{}}}).checkCertificate(ctx, h, m); !errors.Is(err, resolve.ErrCertificate) {
		t.Fatalf("another subject: %v", err)
	}
	// {} is a placeholder.
	h = handle()
	h.Certificate = json.RawMessage(" { } ")
	if st, err := (&global{spends: []ownSource{}}).checkCertificate(ctx, h, m); st != certAbsent || err != nil {
		t.Fatalf("{}: %q %v", st, err)
	}
}

// The reader refuses a name whose served certificate is revoked, as
// REFUSED-KEY, before any host is asked; pay refuses one whose revocation
// it could not check.
func TestRevokedCertificateRefusesTheName(t *testing.T) {
	manifest := fmt.Sprintf(`{"metanet":{"trust":{"name":"LkUp","publicKey":%q},"handles":{"version":"1.0"},"overlays":{"ls_finger":"https://lkup.net"}}}`, brc169Certifier)
	resolved := fmt.Sprintf(`{"metanetHandles":"1.0","handle":"deggen","domain":"lkup.net","identityKey":%q,"certificate":%s,"ttl":60,"revoked":false}`, brc169Subject, brc169Cert)
	routes := map[string]http.HandlerFunc{
		"/manifest.json":                       says(manifest),
		"/.well-known/metanet-handles/resolve": says(resolved),
	}
	home := t.TempDir()
	cfg := config.Defaults()
	cfg.Home, cfg.KnownKeys = home, filepath.Join(home, "known_keys")
	cfg.HeaderURL, cfg.Timeout = "http://127.0.0.1:1", 5*time.Second

	// The test server's certificate names example.com; lkup.net is
	// dialed there and checked under that name.
	dc := discovery(t, routes)
	tr := dc.Transport.(*http.Transport)
	tr.TLSClientConfig = tr.TLSClientConfig.Clone()
	tr.TLSClientConfig.ServerName = "example.com"

	g := &global{cfg: cfg, discovery: dc, spends: []ownSource{fixedSpend{by: strings.Repeat("cd", 32)}}}
	lr, err := resolveAndVerify(context.Background(), g, "deggen@lkup.net", nil)
	if err != nil || lr.Code != verify.RefusedKey || !strings.Contains(lr.Reason, "revoked") || lr.Host != "" {
		t.Fatalf("%+v %v", lr, err)
	}

	g = &global{cfg: cfg, discovery: dc, spends: []ownSource{}}
	if _, _, err := resolveRecipient(context.Background(), g, "deggen@lkup.net"); err == nil || !strings.Contains(err.Error(), "revocation could not be checked") {
		t.Fatalf("pay without a node: %v", err)
	}
	g.spends = []ownSource{fixedSpend{}}
	if pub, _, err := resolveRecipient(context.Background(), g, "deggen@lkup.net"); err != nil || hex.EncodeToString(pub.Compressed()) != brc169Subject {
		t.Fatalf("pay with a node: %v", err)
	}
}

// A domain that declares a certifier and serves no certificate (or {} or
// null) is what a stripped certificate looks like: pay and grant refuse
// it unless -allow-uncertified takes the domain's word. A read keeps
// accepting it, with a warning.
func TestStrippedCertificateRefusesPay(t *testing.T) {
	manifest := fmt.Sprintf(`{"metanet":{"trust":{"name":"LkUp","publicKey":%q},"handles":{"version":"1.0"}}}`, brc169Certifier)
	for _, cert := range []string{``, `,"certificate":{}`, `,"certificate":null`} {
		resolved := fmt.Sprintf(`{"metanetHandles":"1.0","handle":"deggen","domain":"lkup.net","identityKey":%q%s,"ttl":60,"revoked":false}`, brc169Subject, cert)
		dc := discovery(t, map[string]http.HandlerFunc{
			"/manifest.json":                       says(manifest),
			"/.well-known/metanet-handles/resolve": says(resolved),
		})
		tr := dc.Transport.(*http.Transport)
		tr.TLSClientConfig = tr.TLSClientConfig.Clone()
		tr.TLSClientConfig.ServerName = "example.com"
		cfg := config.Defaults()
		cfg.Timeout = 5 * time.Second
		g := &global{cfg: cfg, discovery: dc, spends: []ownSource{fixedSpend{}}}
		_, _, err := resolveRecipient(context.Background(), g, "deggen@lkup.net")
		if err == nil || !strings.Contains(err.Error(), "served no handle certificate") || !strings.Contains(err.Error(), brc169Subject) || !strings.Contains(err.Error(), "-allow-uncertified") {
			t.Fatalf("certificate %q: %v", cert, err)
		}
		g.allowUncertified = true
		if pub, _, err := resolveRecipient(context.Background(), g, "deggen@lkup.net"); err != nil || hex.EncodeToString(pub.Compressed()) != brc169Subject {
			t.Fatalf("certificate %q, -allow-uncertified: %v", cert, err)
		}
	}
	if w := certWarning(&lookupResult{Acct: "a@b.example", Certificate: certAbsent}); !strings.Contains(w, "served no handle certificate") {
		t.Fatal(w)
	}
	if w := certWarning(&lookupResult{Acct: "a@b.example", Certificate: certSigned}); !strings.Contains(w, "revocation was not checked") {
		t.Fatal(w)
	}
	if certWarning(&lookupResult{Certificate: certChecked}) != "" || certWarning(&lookupResult{Certificate: certNone}) != "" {
		t.Fatal("a warning for a checked certificate or no certifier")
	}
}
