package main

// This file is the only one that imports bbox (its boxrec and send
// packages): the office grammar, and an envelope sealed, funded and
// published to a bbox office by bbox's own publisher. Nothing of bbox's
// money code is copied here; the publisher runs over this home's wallet
// and coin, with its own state in <home>/bbox.

import (
	"context"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	ec "github.com/bsv-blockchain/go-sdk/primitives/ec"
	"github.com/bsv-blockchain/go-sdk/transaction"

	"github.com/lightwebinc/bbox/boxrec"
	"github.com/lightwebinc/bbox/send"
	"github.com/lightwebinc/bfinger/internal/publisher/bwallet"
)

const (
	// officeKey is the body key a record names its owner's bbox office by.
	officeKey = "office"
	// officeBox is the box an envelope from bfinger goes to.
	officeBox = "inbox"
	// officePayLife is how long an envelope that carries a payment stays
	// open by default, and officeMinPayLife the least (bbox spec section
	// 10: expires >= created + 7200).
	officePayLife    = 24 * time.Hour
	officeMinPayLife = time.Duration(boxrec.PaymentMinLife) * time.Second
	// officeReclaimAfter is how long after an envelope expires its sender
	// may spend the payment's inputs elsewhere (spec section 10).
	officeReclaimAfter = time.Duration(boxrec.PaymentMargin) * time.Second
	// officeTreeCount sizes the funding trees envelopes are minted from:
	// bfinger sends few, and every carrier carries its tree.
	officeTreeCount = 8
	// deliveryText starts a delivery carried as an envelope's text.
	deliveryText = "bfinger delivery v1\n"
)

// officeStopAfterPay, set by a test, stops a send right after its payment
// is recorded, with nothing given back.
var (
	officeStopAfterPay func() bool
	errOfficeStopped   = errors.New("stopped after the payment was recorded")
)

// checkOffice applies bbox's office identifier grammar.
func checkOffice(s string) error { return boxrec.CheckOffice(s) }

// officeOf is the office a verified record's body names, "" when it names
// none. A value that is not an office identifier is an error: the owner
// meant something, and paying around it would ignore what they asked.
func officeOf(body map[string]any) (string, error) {
	v, ok := body[officeKey]
	if !ok {
		return "", nil
	}
	s, ok := v.(string)
	if !ok {
		return "", fmt.Errorf("the record's %s is not text", officeKey)
	}
	if err := checkOffice(s); err != nil {
		return "", fmt.Errorf("the record's %s %q is not an office identifier: %w", officeKey, abbrev(s), err)
	}
	return s, nil
}

// letter is one envelope to send: a text, a payment of Sats to the
// recipient (none when zero), open for Life (no expiry when zero).
type letter struct {
	Office string
	To     *ec.PublicKey
	Text   string
	Sats   uint64
	Life   time.Duration
	// OnPay, set with a payment, records it before anything is sealed:
	// the payment's coin has left the pool by then, so the record that
	// can put it back must exist before a crash could lose it. An error
	// abandons the send and gives the coin back.
	OnPay func(pay *transaction.Transaction, taken []bwallet.Output, expires uint64) error
}

// lettered is what a sent envelope leaves the sender: the envelope, and
// for a payment the transaction and the coins it took from the pool,
// which a reclaim puts back.
type lettered struct {
	Sent  *send.Sent
	Pay   *transaction.Transaction
	Taken []bwallet.Output
}

// sendLetter seals l, funds its carrier from this home's pool and
// publishes it to the office through the facade. A payment inside it is
// never broadcast here (spec section 10): the recipient internalizes it.
// A carrier that is persisted but not yet published is finished by the
// next envelope this home sends.
func sendLetter(ctx context.Context, g *global, signer *bwallet.Signer, pool *bwallet.Pool, l letter, stderr *os.File) (*lettered, error) {
	if err := checkOffice(l.Office); err != nil {
		return nil, usage(fmt.Sprintf("office %q: %v", abbrev(l.Office), err))
	}
	if l.Sats > 0 && l.Life < officeMinPayLife {
		return nil, usage(fmt.Sprintf("an envelope that carries a payment stays open at least %s, so the recipient has time to internalize it (bbox spec section 10)", officeMinPayLife))
	}
	ep, err := g.plane()
	if err != nil {
		return nil, err
	}
	if ep.chain == nil {
		return nil, usage("an office envelope needs a chain view (chain, or a node's asset)")
	}
	fsrc, err := g.feeSource(ep)
	if err != nil {
		return nil, err
	}
	fees, err := fsrc.Fees(ctx)
	if err != nil {
		return nil, fmt.Errorf("fee policy: %w", err)
	}
	hc := g.headers()
	hc.Timeout = g.cfg.Timeout
	dir := filepath.Join(g.cfg.Home, "bbox")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	st, err := send.LoadState(dir, signer.IdentityHex())
	if err != nil {
		return nil, err
	}
	legs := send.Legs{Settler: ep.settle, Chain: ep.chain, Arcade: ep.arcade, Facade: ep.facade, Headers: hc}
	o := send.Options{TreeCount: officeTreeCount, TreeSats: 1, Ahead: 2, Fees: fees, ObjectBound: 1 << 20,
		Poll: 2 * time.Second, Wait: 10 * time.Minute}
	eng, err := send.New(st, signer, pool, legs, o)
	if err != nil {
		return nil, err
	}
	eng.Note = func(format string, a ...any) { fmt.Fprintf(stderr, strings.TrimRight(format, "\n")+"\n", a...) }
	defer func() { _ = eng.Close(context.WithoutCancel(ctx)) }()
	if err := eng.Start(ctx); err != nil {
		return nil, err
	}
	now := uint64(time.Now().Unix()) //nolint:gosec // a clock after 1970
	lt := send.Letter{Office: l.Office, To: l.To.Compressed(), Box: officeBox, Created: now}
	if l.Life > 0 {
		lt.Expires = now + uint64(l.Life/time.Second)
	}
	doc := &boxrec.Object{}
	if l.Text != "" {
		doc.Set(boxrec.PlainBody, l.Text)
	}
	out := &lettered{}
	if l.Sats > 0 {
		before := map[string]bwallet.Output{}
		for _, c := range pool.Outputs() {
			before[c.Outpoint()] = c
		}
		p, err := eng.Payment(ctx, hex.EncodeToString(l.To.Compressed()), l.Sats)
		if err != nil {
			return nil, err
		}
		// The coin the payment spends left the pool: kept with the
		// sender's record of the payment, so a reclaim can put it back.
		after := map[string]bool{}
		for _, c := range pool.Outputs() {
			after[c.Outpoint()] = true
		}
		for _, in := range p.Tx.Inputs {
			op := (&bwallet.Output{TxID: in.SourceTXID.String(), Vout: in.SourceTxOutIndex}).Outpoint()
			if c, ok := before[op]; ok && !after[op] {
				out.Taken = append(out.Taken, c)
			}
		}
		if l.OnPay != nil {
			if err := l.OnPay(p.Tx, out.Taken, lt.Expires); err != nil {
				p.Abort()
				return nil, err
			}
		}
		// A test stops here, as a run that died would: the coin is out of
		// the pool and only the record written above knows it.
		if officeStopAfterPay != nil && officeStopAfterPay() {
			return nil, errOfficeStopped
		}
		doc.Set(boxrec.PlainPayment, p.Member)
		lt.Pay, out.Pay = p, p.Tx
	}
	plain, err := boxrec.Canonical(doc)
	if err == nil {
		if _, perr := boxrec.ParsePlaintext(plain); perr != nil {
			err = fmt.Errorf("the envelope breaks the recipient's rules (%s): %w", boxrec.Reason(perr), perr)
		}
	}
	if err != nil {
		lt.Pay.Abort()
		return nil, err
	}
	lt.Plaintext = plain
	sent, err := eng.Envelope(ctx, lt)
	out.Sent = sent
	if err != nil && sent == nil {
		return nil, err
	}
	return out, err
}

// deliveryLine is how many base64 characters one line of a delivery's
// text holds: a reader prints at most 512 columns of a line (bbox bounds
// every line it shows), so a delivery on one line would be cut.
const deliveryLine = 64

// deliveryLetter is a delivery as an envelope's text, and back.
func deliveryLetter(handoff []byte) string {
	b64 := base64.StdEncoding.EncodeToString(handoff)
	var sb strings.Builder
	sb.WriteString(deliveryText)
	for len(b64) > deliveryLine {
		sb.WriteString(b64[:deliveryLine])
		sb.WriteByte('\n')
		b64 = b64[deliveryLine:]
	}
	sb.WriteString(b64)
	return sb.String()
}

// unwrapDelivery returns the handoff a delivery's envelope text carries,
// or raw itself when it is not one.
func unwrapDelivery(raw []byte) ([]byte, error) {
	rest, ok := strings.CutPrefix(string(raw), deliveryText)
	if !ok {
		return raw, nil
	}
	b, err := base64.StdEncoding.DecodeString(strings.TrimSpace(rest))
	if err != nil {
		return nil, errors.New("a delivery's envelope text whose body is not base64")
	}
	return b, nil
}
