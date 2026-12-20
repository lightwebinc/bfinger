package main

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bsv-blockchain/go-sdk/transaction"

	"github.com/lightwebinc/bbox/boxrec"
	"github.com/lightwebinc/bcommon/guard"
	"github.com/lightwebinc/bcommon/nodeapi"
	"github.com/lightwebinc/bcommon/pushdrop"
	"github.com/lightwebinc/bfinger/internal/config"
	"github.com/lightwebinc/bfinger/internal/publisher/bwallet"
)

// envelopesTo are the bbox envelopes the host was handed for identity to,
// newest last.
func envelopesTo(t *testing.T, h *fakeHost, to string) []*boxrec.Envelope {
	t.Helper()
	h.mu.Lock()
	defer h.mu.Unlock()
	var out []*boxrec.Envelope
	for _, b := range h.Other {
		_, tx, _, err := guard.ParseBEEF(b, guard.DefaultBound)
		if err != nil || tx == nil || len(tx.Outputs) == 0 {
			continue
		}
		rec, ok := pushdrop.FirstPush(*tx.Outputs[0].LockingScript)
		if !ok {
			continue
		}
		if e, err := boxrec.DecodeEnvelope(rec); err == nil && hex.EncodeToString(e.To) == to {
			out = append(out, e)
		}
	}
	return out
}

// readEnvelope runs the recipient's checks on e (bbox spec section 4.7):
// content, decryption by the recipient's wallet, plaintext, and, when it
// carries one, the payment against the recipient's headers.
func readEnvelope(t *testing.T, r *e2eHome, e *boxrec.Envelope) (*boxrec.Plaintext, *transaction.Transaction) {
	t.Helper()
	w, err := bwallet.Open(r.home)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	c, err := boxrec.CheckContent(e)
	if err != nil {
		t.Fatalf("content: %v", err)
	}
	raw, err := boxrec.Open(ctx, w, "bfinger", c, e.From)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	pt, err := boxrec.ParsePlaintext(raw)
	if err != nil {
		t.Fatalf("plaintext: %v", err)
	}
	if pt.Payment == nil {
		return pt, nil
	}
	tx, err := boxrec.CheckPayment(ctx, w, "bfinger", e, pt.Payment, r.chain, uint64(time.Now().Unix())) //nolint:gosec // a clock after 1970
	if err != nil {
		t.Fatalf("the recipient refuses the payment: %v", err)
	}
	return pt, tx
}

func readNotice(t *testing.T, e *e2eHome, txid string) Notice {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(e.home, "payments", txid+".json"))
	if err != nil {
		t.Fatal(err)
	}
	var n Notice
	if err := json.Unmarshal(raw, &n); err != nil {
		t.Fatal(err)
	}
	return n
}

func poolHolds(t *testing.T, home, outpoint, txid string) (has, change bool) {
	t.Helper()
	p, err := bwallet.OpenPool(home)
	if err != nil {
		t.Fatal(err)
	}
	for _, o := range p.Outputs() {
		has = has || o.Outpoint() == outpoint
		change = change || o.TxID == txid
	}
	return has, change
}

// A record that names an office is paid inside an envelope to it: the
// payment is never broadcast by the payer, the recipient's own checks
// accept it, and the payer takes the coin back only an hour after the
// envelope expires, and only while the chain shows it unspent.
func TestPayThroughTheRecordsOffice(t *testing.T) {
	office, err := boxrec.NewOffice("finger", nil)
	if err != nil {
		t.Fatal(err)
	}
	alice := newE2EHome(t)
	bob := alice.peer()
	bob.must("fund", "-blocks", "102")
	bob.must("create", "bob@example.com", "-set", "office="+office, "-yes")
	if code := bob.run("status", "-set", "office=not an office", "-yes"); code != 2 || !strings.Contains(bob.stderr, "not a bbox office identifier") {
		t.Fatalf("a bad office: exit %d %s", code, bob.stderr)
	}
	bobKey := bob.identity()

	alice.must("pay", bobKey, "5000")
	if !strings.Contains(alice.stdout, "would pay 5000 sat") || !strings.Contains(alice.stdout, office) {
		t.Fatalf("without -yes: %s", alice.stdout)
	}
	alice.must("pay", bobKey, "5000", "-m", "for the coffee", "-yes")
	if !strings.Contains(alice.stdout, "inside an envelope to office "+office) {
		t.Fatalf("pay: %s\n%s", alice.stdout, alice.stderr)
	}
	envs := envelopesTo(t, alice.host, bobKey)
	if len(envs) != 1 || envs[0].Office != office || envs[0].Expires < envs[0].Created+7200 {
		t.Fatalf("envelopes: %+v", envs)
	}
	pt, tx := readEnvelope(t, bob, envs[0])
	if pt.Body == nil || *pt.Body != "for the coffee" || tx == nil {
		t.Fatalf("plaintext %+v", pt)
	}
	payTxid := tx.TxID().String()
	if alice.chain.Tx(payTxid) != nil {
		t.Fatal("the payer broadcast the payment")
	}
	n := readNotice(t, alice, payTxid)
	if n.Protocol != "bbox" || n.Office != office || len(n.Taken) != 1 || n.Expires != envs[0].Expires {
		t.Fatalf("record %+v", n)
	}
	coin := n.Taken[0].Outpoint()
	if has, change := poolHolds(t, alice.home, coin, payTxid); has || !change {
		t.Fatalf("after pay: coin in pool %v, change held %v", has, change)
	}
	if code := bob.run("receive", filepath.Join(alice.home, "payments", payTxid+".json")); code != 1 || !strings.Contains(bob.stderr, "takes it from the envelope with bbox") {
		t.Fatalf("receive of a sender's record: exit %d %s", code, bob.stderr)
	}

	// Open: nothing to reclaim yet.
	alice.must("reclaim", "-yes")
	if !strings.Contains(alice.stdout, "open; reclaimable after") {
		t.Fatalf("reclaim while open: %s", alice.stdout)
	}
	// An hour past expiry, unspent: listed without -yes, reclaimed with it.
	reclaimNow = func() time.Time { return time.Unix(int64(n.Expires), 0).Add(time.Hour + time.Second) } //nolint:gosec // test clock
	t.Cleanup(func() { reclaimNow = time.Now })
	alice.must("reclaim")
	if !strings.Contains(alice.stdout, "reclaimed (pass -yes to record it)") {
		t.Fatalf("reclaim without -yes: %s", alice.stdout)
	}
	if has, _ := poolHolds(t, alice.home, coin, payTxid); has {
		t.Fatal("reclaim without -yes changed the pool")
	}
	alice.must("reclaim", "-yes")
	if has, change := poolHolds(t, alice.home, coin, payTxid); !has || change {
		t.Fatalf("after reclaim: coin in pool %v, change held %v\n%s", has, change, alice.stdout)
	}
	if readNotice(t, alice, payTxid).Settled != "reclaimed" {
		t.Fatal("not recorded as reclaimed")
	}
	alice.must("reclaim", "-yes")
	if !strings.Contains(alice.stdout, "no open payments") {
		t.Fatalf("reclaim twice: %s", alice.stdout)
	}

	// A payment the recipient internalized (broadcast) is never reclaimed.
	reclaimNow = time.Now
	alice.must("pay", bobKey, "3000", "-yes")
	envs = envelopesTo(t, alice.host, bobKey)
	_, tx = readEnvelope(t, bob, envs[len(envs)-1])
	if err := alice.chain.Send(tx); err != nil {
		t.Fatal(err)
	}
	n = readNotice(t, alice, tx.TxID().String())
	reclaimNow = func() time.Time { return time.Unix(int64(n.Expires), 0).Add(2 * time.Hour) } //nolint:gosec // test clock
	alice.must("reclaim", "-yes")
	if readNotice(t, alice, n.Txid).Settled != "internalized" {
		t.Fatalf("internalized payment: %s", alice.stdout)
	}
	if has, _ := poolHolds(t, alice.home, n.Taken[0].Outpoint(), n.Txid); has {
		t.Fatal("an internalized payment's coin went back in the pool")
	}

	// -broadcast pays on chain as before, office or not.
	alice.must("pay", bobKey, "1000", "-broadcast", "-yes")
	if !strings.Contains(alice.stdout, "notice") {
		t.Fatalf("-broadcast: %s", alice.stdout)
	}
	if code := alice.run("pay", bobKey, "1000", "-broadcast", "-office", office); code != 2 {
		t.Fatalf("-office with -broadcast: exit %d", code)
	}
	if code := alice.run("pay", bobKey, "1000", "-office", office, "-expires", "1h", "-yes"); code != 2 || !strings.Contains(alice.stderr, "at least") {
		t.Fatalf("-expires 1h: exit %d %s", code, alice.stderr)
	}
}

// A recipient with no record is paid on chain; a delivery sent to an
// office opens from the envelope's text.
func TestOfficeFallbacksAndDeliveryText(t *testing.T) {
	alice := newE2EHome(t)
	bob := alice.peer()
	alice.must("pay", bob.identity(), "2000", "-yes")
	if !strings.Contains(alice.stderr, "publishes no record") || !strings.Contains(alice.stdout, "notice") {
		t.Fatalf("no record: %s\n%s", alice.stdout, alice.stderr)
	}
	// A record that cannot be read stops pay (fail closed), naming the
	// deliberate way to pay on chain.
	bobKey := bob.identity()
	alice.extra = []string{"-host", "http://127.0.0.1:1"}
	if code := alice.run("pay", bobKey, "2000", "-yes"); code != 1 || !strings.Contains(alice.stderr, "could not be read") ||
		!strings.Contains(alice.stderr, "bfinger pay "+bobKey+" SATS -broadcast") {
		t.Fatalf("unreadable record: exit %d %s", code, alice.stderr)
	}
	alice.extra = nil
	h := []byte{0xa1, 0x01, 0x02}
	back, err := unwrapDelivery([]byte(deliveryLetter(h) + "\n"))
	if err != nil || string(back) != string(h) {
		t.Fatalf("delivery text: %x %v", back, err)
	}
	big := make([]byte, 1200)
	for i := range big {
		big[i] = byte(i)
	}
	txt := deliveryLetter(big)
	for _, l := range strings.Split(txt, "\n") {
		if len(l) > deliveryLine {
			t.Fatalf("a line of %d characters: a reader cuts lines over 512 columns", len(l))
		}
	}
	if back, err := unwrapDelivery([]byte(txt)); err != nil || string(back) != string(big) {
		t.Fatalf("a long delivery's text: %v", err)
	}
	if raw, _ := unwrapDelivery(h); string(raw) != string(h) {
		t.Fatal("a delivery file changed")
	}
	if _, err := unwrapDelivery([]byte(deliveryText + "!!")); err == nil {
		t.Fatal("bad base64 accepted")
	}
	if _, err := officeOf(map[string]any{"office": "Nope"}); err == nil {
		t.Fatal("a bad office in a record accepted")
	}
	if o, err := officeOf(map[string]any{}); o != "" || err != nil {
		t.Fatal(o, err)
	}
}

// A delivery sent in an envelope to the reader's office opens from the
// envelope's text, as the file does.
func TestGrantThroughAnOffice(t *testing.T) {
	office, err := boxrec.NewOffice("finger", nil)
	if err != nil {
		t.Fatal(err)
	}
	e := newE2EHome(t)
	e.must("create", "alice@example.com", "-private", "note=for bob only", "-yes")
	bob := e.peer()
	bobKey := bob.identity()
	if code := e.run("grant", "note", bobKey, "-release-only", "-office", office); code != 2 {
		t.Fatalf("-release-only with -office: exit %d", code)
	}
	if code := e.run("grant", "note", bobKey, "-office", "Nope", "-yes"); code != 2 {
		t.Fatalf("a bad office: exit %d", code)
	}
	e.must("grant", "note", bobKey, "-office", office, "-yes")
	if !strings.Contains(e.stdout, "to office "+office) {
		t.Fatalf("grant: %s\n%s", e.stdout, e.stderr)
	}
	envs := envelopesTo(t, e.host, bobKey)
	if len(envs) != 1 {
		t.Fatalf("envelopes: %d", len(envs))
	}
	pt, tx := readEnvelope(t, bob, envs[0])
	if pt.Body == nil || tx != nil || !strings.HasPrefix(*pt.Body, deliveryText) {
		t.Fatalf("plaintext %+v", pt)
	}
	text := filepath.Join(t.TempDir(), "message.txt")
	if err := os.WriteFile(text, []byte(*pt.Body), 0o600); err != nil {
		t.Fatal(err)
	}
	bob.must("open", text, "-yes")
	if !strings.Contains(bob.stdout, "for bob only") {
		t.Fatalf("open from the envelope's text: %s\n%s", bob.stdout, bob.stderr)
	}
}

// onlyNotice is the one payment record in a home.
func onlyNotice(t *testing.T, e *e2eHome) Notice {
	t.Helper()
	paths, _ := filepath.Glob(filepath.Join(e.home, "payments", "*.json"))
	if len(paths) != 1 {
		t.Fatalf("%d payment records", len(paths))
	}
	return readNotice(t, e, strings.TrimSuffix(filepath.Base(paths[0]), ".json"))
}

// A run that stops between taking the payment's coin and sealing the
// envelope leaves the record written before it: reclaim still finds the
// coin and puts it back once the envelope's time is past.
func TestReclaimAfterAStopBetweenPaymentAndEnvelope(t *testing.T) {
	office, err := boxrec.NewOffice("finger", nil)
	if err != nil {
		t.Fatal(err)
	}
	alice := newE2EHome(t)
	bob := alice.peer()
	officeStopAfterPay = func() bool { return true }
	code := alice.run("pay", bob.identity(), "4000", "-office", office, "-yes")
	officeStopAfterPay = nil
	if code == 0 {
		t.Fatal("the stopped pay succeeded")
	}
	if len(envelopesTo(t, alice.host, bob.identity())) != 0 {
		t.Fatal("an envelope left after the stop")
	}
	n := onlyNotice(t, alice)
	if len(n.Taken) != 1 || n.Envelope != "" || n.Expires == 0 || n.BeefHex == "" {
		t.Fatalf("record written before the envelope: %+v", n)
	}
	coin := n.Taken[0].Outpoint()
	if has, _ := poolHolds(t, alice.home, coin, n.Txid); has {
		t.Fatal("the coin is still in the pool after the stop")
	}
	reclaimNow = func() time.Time { return time.Unix(int64(n.Expires), 0).Add(2 * time.Hour) } //nolint:gosec // test clock
	t.Cleanup(func() { reclaimNow = time.Now })
	alice.must("reclaim", "-yes")
	if has, change := poolHolds(t, alice.home, coin, n.Txid); !has || change {
		t.Fatalf("after reclaim: coin %v, change %v\n%s", has, change, alice.stdout)
	}
}

// A payment one of whose coins something else spent can never be: reclaim
// returns the coins still unspent, drops the payment's change, and does
// so only with -yes.
func TestReclaimAPaymentSpentElsewhere(t *testing.T) {
	office, err := boxrec.NewOffice("finger", nil)
	if err != nil {
		t.Fatal(err)
	}
	alice := newE2EHome(t)
	bob := alice.peer()
	alice.must("pay", bob.identity(), "4000", "-office", office, "-yes")
	n := onlyNotice(t, alice)
	// A second coin the record names, still unspent, taken out of the pool
	// as a payment with two inputs would have taken it.
	p, err := bwallet.OpenPool(alice.home)
	if err != nil {
		t.Fatal(err)
	}
	var extra bwallet.Output
	for _, o := range p.Outputs() {
		if !o.Unproven && o.TxID != n.Txid {
			extra = o
			break
		}
	}
	if extra.TxID == "" {
		t.Fatal("no second coin")
	}
	if _, err := p.Remove(extra); err != nil {
		t.Fatal(err)
	}
	n.Taken = append(n.Taken, extra)
	cfg := config.Defaults()
	cfg.Home = alice.home
	if _, err := writeNotice(&global{cfg: cfg}, &n); err != nil {
		t.Fatal(err)
	}
	by := strings.Repeat("ab", 32)
	alice.chain.SpendElsewhere(n.Taken[0].TxID, n.Taken[0].Vout, by)

	alice.must("reclaim")
	if !strings.Contains(alice.stdout, "spent by "+by+" (pass -yes") || readNotice(t, alice, n.Txid).Settled != "" {
		t.Fatalf("without -yes: %s", alice.stdout)
	}
	if has, change := poolHolds(t, alice.home, extra.Outpoint(), n.Txid); has || !change {
		t.Fatal("reclaim without -yes changed the pool")
	}
	alice.must("reclaim", "-yes")
	if has, change := poolHolds(t, alice.home, extra.Outpoint(), n.Txid); !has || change {
		t.Fatalf("after reclaim: unspent coin back %v, dead change kept %v\n%s", has, change, alice.stdout)
	}
	if has, _ := poolHolds(t, alice.home, n.Taken[0].Outpoint(), n.Txid); has {
		t.Fatal("the coin spent elsewhere came back")
	}
	if s := readNotice(t, alice, n.Txid).Settled; !strings.HasPrefix(s, "spent by "+by) || !strings.Contains(s, "1 coin(s) back") {
		t.Fatalf("settled %q", s)
	}
}

type spendAnswer string

func (s spendAnswer) Spender(context.Context, string, uint32) (string, error) { return string(s), nil }

// Every chain source must show a coin unspent: one that names a spender
// is enough to keep it out of the pool.
func TestReclaimNeedsEverySourceToAgree(t *testing.T) {
	n := &Notice{Txid: strings.Repeat("11", 32), Taken: []bwallet.Output{{TxID: strings.Repeat("22", 32)}}}
	other := strings.Repeat("33", 32)
	v, err := takenState(context.Background(), []nodeapi.SpendSource{spendAnswer(""), spendAnswer(other)}, n)
	if err != nil || v.other != other || len(v.unspent) != 0 {
		t.Fatalf("%+v %v", v, err)
	}
	v, _ = takenState(context.Background(), []nodeapi.SpendSource{spendAnswer(""), spendAnswer(n.Txid)}, n)
	if !v.internalized {
		t.Fatalf("%+v", v)
	}
	v, _ = takenState(context.Background(), []nodeapi.SpendSource{spendAnswer(""), spendAnswer("")}, n)
	if len(v.unspent) != 1 || v.other != "" || v.internalized {
		t.Fatalf("%+v", v)
	}
}
