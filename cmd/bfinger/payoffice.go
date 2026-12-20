package main

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	ec "github.com/bsv-blockchain/go-sdk/primitives/ec"
	"github.com/bsv-blockchain/go-sdk/transaction"

	"github.com/lightwebinc/bcommon/funding"
	"github.com/lightwebinc/bcommon/nodeapi"
	"github.com/lightwebinc/bfinger/internal/publisher/bwallet"
	"github.com/lightwebinc/bfinger/internal/reader/verify"
)

// isKeyArg reports whether a recipient was given as an identity key.
func isKeyArg(arg string) bool {
	kb, err := hex.DecodeString(arg)
	return err == nil && len(kb) == 33
}

// recordOffice reads the recipient's record and returns the bbox office its
// body names, "" when the recipient publishes no record or names no
// office. A record that cannot be read is an error, not a reason to pay
// on chain: the owner may have asked to be paid through an office.
func recordOffice(ctx context.Context, g *global, acct string, recipient *ec.PublicKey, stderr *os.File) (string, error) {
	key := hex.EncodeToString(recipient.Compressed())
	hint := fmt.Sprintf("to pay on chain deliberately, pay the identity key with -broadcast (bfinger pay %s SATS -broadcast), or pass -office OFFICE to pay through an office", key)
	lr, err := resolveAndVerify(ctx, g, acct, stderr)
	if err != nil {
		var ee *exitError
		if errors.As(err, &ee) && ee.code == 2 {
			return "", err
		}
		return "", &exitError{1, fmt.Sprintf("pay: the record of %s, read for its office, could not be read (%v); %s", acct, err, hint)}
	}
	switch {
	case lr.Code == verify.NoToken:
		fmt.Fprintf(stderr, "%s publishes no record, so no office: paying on chain\n", acct)
		return "", nil
	case !lr.Code.OK():
		return "", &exitError{1, fmt.Sprintf("pay: the record of %s, read for its office, is %s (%s); %s", acct, lr.Code, lr.Reason, hint)}
	case lr.Identity != hex.EncodeToString(recipient.Compressed()):
		return "", &exitError{1, fmt.Sprintf("pay: the record read for %s is not the identity its name resolved to; %s", acct, hint)}
	}
	office, err := officeOf(lr.Body)
	if err != nil {
		return "", &exitError{1, fmt.Sprintf("pay: %v; %s", err, hint)}
	}
	return office, nil
}

// officePay is one payment through an office.
type officePay struct {
	office, name, text string
	to                 *ec.PublicKey
	sats               uint64
	life               time.Duration
	yes                bool
}

// payThroughOffice pays inside an envelope to the recipient's bbox office
// (bbox spec section 10): the payment is never broadcast here; the
// recipient internalizes it, which broadcasts it, until an hour before the
// envelope expires, and `reclaim` takes the coin back an hour after.
func payThroughOffice(ctx context.Context, g *global, p officePay, stdout, stderr *os.File) error {
	if p.life < officeMinPayLife {
		return usage(fmt.Sprintf("pay: -expires %s: an envelope that carries a payment stays open at least %s (bbox spec section 10)", p.life, officeMinPayLife))
	}
	if err := checkOffice(p.office); err != nil {
		return usage(fmt.Sprintf("pay: office %q: %v", abbrev(p.office), err))
	}
	if !p.yes {
		fmt.Fprintf(stdout, "would pay %d sat to %s inside an envelope to office %s, open %s; nothing sent (pass -yes)\n", p.sats, p.name, p.office, p.life)
		return nil
	}
	if g.cfg.Wallet == "wire" || g.cfg.Funding == "wallet" {
		return usage(fmt.Sprintf("pay through office %s needs the embedded wallet and funding = home: bbox's publisher signs and funds from this home. To pay on chain instead, pay with -broadcast", p.office))
	}
	e, err := g.wallet()
	if err != nil {
		return err
	}
	text := p.text
	if text == "" {
		text = fmt.Sprintf("a payment of %d sat, sent with bfinger", p.sats)
	}
	n := Notice{Protocol: "bbox", SenderKeyHex: e.Signer().IdentityHex(), RecipientKeyHex: hex.EncodeToString(p.to.Compressed()),
		Satoshis: p.sats, Office: p.office}
	path := ""
	// The record is written as soon as the payment exists, before anything
	// is sealed: from then on the coin is out of the pool, and this record
	// is what puts it back.
	onPay := func(tx *transaction.Transaction, taken []bwallet.Output, expires uint64) error {
		if len(taken) == 0 {
			return errors.New("pay: the coin the payment spends could not be identified, so it could never be reclaimed; nothing sent")
		}
		beef, err := funding.BEEF(tx)
		if err != nil {
			return fmt.Errorf("pay: the payment's BEEF: %w; nothing sent", err)
		}
		n.Txid, n.BeefHex, n.Taken, n.Expires, n.SentAt = tx.TxID().String(), hex.EncodeToString(beef), taken, expires, time.Now().UTC()
		var werr error
		if path, werr = writeNotice(g, &n); werr != nil {
			return fmt.Errorf("pay: the payment's record could not be written (%w); nothing sent", werr)
		}
		return nil
	}
	res, err := sendLetter(ctx, g, e.Signer(), e.Pool, letter{Office: p.office, To: p.to, Text: text, Sats: p.sats, Life: p.life, OnPay: onPay}, stderr)
	if res == nil {
		return err
	}
	n.Envelope = res.Sent.Txid
	if _, werr := writeNotice(g, &n); werr != nil {
		fmt.Fprintf(stderr, "payment %s is in envelope %s; its record %s still lacks the envelope: %v\n", n.Txid, n.Envelope, path, werr)
	}
	if err != nil {
		fmt.Fprintf(stdout, "envelope %s to office %s is persisted and not yet published (%v); the next envelope this home sends publishes it\n  record %s\n", n.Envelope, p.office, err, path)
		return nil
	}
	closes := time.Unix(int64(n.Expires), 0).UTC() //nolint:gosec // a clock before 2262
	fmt.Fprintf(stdout, "paid %d sat to %s inside an envelope to office %s\n  envelope %s\n  payment  %s (not broadcast: the recipient internalizes it before %s)\n  reclaim  after %s, if it is not taken: bfinger reclaim -yes\n  record   %s\n",
		p.sats, p.name, p.office, n.Envelope, n.Txid, closes.Add(-officeReclaimAfter).Format(time.RFC3339),
		closes.Add(officeReclaimAfter).Format(time.RFC3339), path)
	return nil
}

// writeNotice writes n to the home's payments directory.
func writeNotice(g *global, n *Notice) (string, error) {
	dir := filepath.Join(g.cfg.Home, "payments")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	raw, err := json.MarshalIndent(n, "", "  ")
	if err != nil {
		return "", err
	}
	path := filepath.Join(dir, n.Txid+".json")
	return path, os.WriteFile(path, append(raw, '\n'), 0o600)
}

const reclaimHelp = `usage: bfinger reclaim [-yes]

Settle every payment this home sent inside a bbox envelope. A payment the
recipient internalized is recorded as such. One an hour past its
envelope's expiry, whose coin every chain source configured (the chain
view and each node) shows unspent, mempool included, is reclaimed: the
coin goes back in the pool and the payment's change leaves it (bbox spec
section 10). A payment whose coin was spent by anything else can never
be: what is left of it goes back. Without -yes it lists and changes
nothing.`

// reclaimNow is the clock reclaim judges expiry by; tests move it.
var reclaimNow = time.Now

// cmdReclaim settles the payments sent through an office.
func cmdReclaim(ctx context.Context, g *global, args []string, stdout, stderr *os.File) error {
	if helped(args, stdout, reclaimHelp) {
		return nil
	}
	fs := flag.NewFlagSet("reclaim", flag.ContinueOnError)
	fs.SetOutput(stderr)
	yes := fs.Bool("yes", false, "settle and put reclaimed coin back in the pool; without it nothing changes")
	pos, err := collectPositional(fs, args)
	if err != nil {
		return err
	}
	if len(pos) != 0 {
		return usage("reclaim [-yes]")
	}
	sources, err := reclaimSources(g)
	if err != nil {
		return err
	}
	paths, _ := filepath.Glob(filepath.Join(g.cfg.Home, "payments", "*.json"))
	var pool *bwallet.Pool
	now := reclaimNow()
	open := 0
	for _, path := range paths {
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		var n Notice
		if json.Unmarshal(raw, &n) != nil || n.Protocol != "bbox" || n.Settled != "" {
			continue
		}
		open++
		if len(n.Taken) == 0 {
			fmt.Fprintf(stdout, "%s  the record names no coin: nothing to reclaim\n", n.Txid)
			continue
		}
		v, err := takenState(ctx, sources, &n)
		if err != nil {
			fmt.Fprintf(stdout, "%s  a chain source could not answer (%v); asked again next time\n", n.Txid, err)
			continue
		}
		var settled string
		var back []bwallet.Output
		switch {
		case v.internalized:
			settled = "internalized"
		case v.other != "":
			// The payment can never be: one of its coins is spent by
			// something else. What is left goes back.
			settled, back = "spent by "+v.other, v.unspent
		case n.Expires == 0 || n.Expires < uint64(n.SentAt.Unix())+uint64(officeMinPayLife/time.Second): //nolint:gosec // a clock after 1970
			fmt.Fprintf(stdout, "%s  the record has no valid expiry, so it is never reclaimed here\n", n.Txid)
			continue
		case now.Before(time.Unix(int64(n.Expires), 0).Add(officeReclaimAfter)): //nolint:gosec // a clock before 2262
			fmt.Fprintf(stdout, "%s  %d sat to office %s: open; reclaimable after %s\n", n.Txid, n.Satoshis, n.Office,
				time.Unix(int64(n.Expires), 0).Add(officeReclaimAfter).UTC().Format(time.RFC3339)) //nolint:gosec // a clock before 2262
			continue
		default:
			settled, back = "reclaimed", v.unspent
		}
		if !*yes {
			fmt.Fprintf(stdout, "%s  %d sat: %s (pass -yes to record it)\n", n.Txid, n.Satoshis, settled)
			continue
		}
		if settled != "internalized" {
			if pool == nil {
				if _, pool, err = g.signer(ctx); err != nil {
					return err
				}
			}
			if err := reclaimCoin(pool, &n, back); err != nil {
				return fmt.Errorf("reclaim %s: %w", n.Txid, err)
			}
			if len(back) > 0 && settled != "reclaimed" {
				settled += fmt.Sprintf("; %d coin(s) back in the pool", len(back))
			}
		}
		n.Settled = settled
		if _, err := writeNotice(g, &n); err != nil {
			return err
		}
		fmt.Fprintf(stdout, "%s  %d sat: %s\n", n.Txid, n.Satoshis, n.Settled)
	}
	if open == 0 {
		fmt.Fprintln(stdout, "no open payments sent through an office")
	}
	return nil
}

// reclaimSources are every chain source reclaim asks: the chain view and
// each node configured. Each must show a coin unspent before it goes back.
func reclaimSources(g *global) ([]nodeapi.SpendSource, error) {
	var out []nodeapi.SpendSource
	chain, err := g.chainView()
	if err != nil {
		return nil, err
	}
	if chain != nil {
		out = append(out, chain)
	}
	for _, s := range g.ownSpends() {
		out = append(out, s)
	}
	if len(out) == 0 {
		return nil, usage("reclaim asks the chain whether a payment's coin is spent: set chain, or a node's asset")
	}
	return out, nil
}

// taken is what the chain says of a payment's coins.
type taken struct {
	internalized bool
	other        string
	unspent      []bwallet.Output
}

// takenState asks every source about every coin the payment took. Any one
// source naming a spender is enough: the payment itself means the
// recipient internalized it, anything else means it can never be.
func takenState(ctx context.Context, sources []nodeapi.SpendSource, n *Notice) (taken, error) {
	var v taken
	for _, o := range n.Taken {
		by := ""
		for _, s := range sources {
			b, err := s.Spender(ctx, o.TxID, o.Vout)
			if err != nil {
				return v, err
			}
			if b != "" {
				by = b
				break
			}
		}
		switch {
		case by == "":
			v.unspent = append(v.unspent, o)
		case strings.EqualFold(by, n.Txid):
			v.internalized = true
		case v.other == "":
			v.other = by
		}
	}
	return v, nil
}

// reclaimCoin puts back the coins of a payment that will never be, and
// takes the payment's change, which can now never be either, out of the
// pool.
func reclaimCoin(pool *bwallet.Pool, n *Notice, back []bwallet.Output) error {
	for _, o := range pool.Outputs() {
		if strings.EqualFold(o.TxID, n.Txid) {
			if _, err := pool.Remove(o); err != nil {
				return err
			}
		}
	}
	if len(back) == 0 {
		return nil
	}
	return pool.ReturnAll(back)
}
