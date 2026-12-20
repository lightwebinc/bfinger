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
	hint := "pass -office OFFICE to pay through an office, or -broadcast to pay on chain"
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
		return usage("pay through an office needs the embedded wallet and funding = home: bbox's publisher signs and funds from this home")
	}
	e, err := g.wallet()
	if err != nil {
		return err
	}
	text := p.text
	if text == "" {
		text = fmt.Sprintf("a payment of %d sat, sent with bfinger", p.sats)
	}
	res, err := sendLetter(ctx, g, e.Signer(), e.Pool, letter{Office: p.office, To: p.to, Text: text, Sats: p.sats, Life: p.life}, stderr)
	if res == nil {
		return err
	}
	n := Notice{Protocol: "bbox", SenderKeyHex: e.Signer().IdentityHex(), RecipientKeyHex: hex.EncodeToString(p.to.Compressed()),
		Txid: res.Pay.TxID().String(), Satoshis: p.sats, SentAt: time.Now().UTC(), Office: p.office,
		Envelope: res.Sent.Txid, Expires: res.Sent.Expires, Taken: res.Taken}
	if beef, berr := funding.BEEF(res.Pay); berr == nil {
		n.BeefHex = hex.EncodeToString(beef)
	}
	path, werr := writeNotice(g, &n)
	if werr != nil {
		return fmt.Errorf("payment %s is in envelope %s, and its record could not be written: %w", n.Txid, n.Envelope, werr)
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
envelope's expiry, whose coin the chain view shows unspent, mempool
included, is reclaimed: the coin goes back in the pool and the payment's
change leaves it (bbox spec section 10). Without -yes nothing changes.`

// reclaimNow is the clock reclaim judges expiry by; tests move it.
var reclaimNow = time.Now

// cmdReclaim settles the payments sent through an office.
func cmdReclaim(ctx context.Context, g *global, args []string, stdout, stderr *os.File) error {
	if helped(args, stdout, reclaimHelp) {
		return nil
	}
	fs := flag.NewFlagSet("reclaim", flag.ContinueOnError)
	fs.SetOutput(stderr)
	yes := fs.Bool("yes", false, "put reclaimed coin back in the pool; without it nothing changes")
	pos, err := collectPositional(fs, args)
	if err != nil {
		return err
	}
	if len(pos) != 0 {
		return usage("reclaim [-yes]")
	}
	chain, err := g.chainView()
	if err != nil {
		return err
	}
	if chain == nil {
		return usage("reclaim asks a chain view whether a payment's coin is spent: set chain, or a node's asset")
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
		tx, err := noticeTx(&n)
		if err != nil {
			fmt.Fprintf(stdout, "%s  unreadable record: %v\n", n.Txid, err)
			continue
		}
		verdict, err := spentBy(ctx, chain, tx)
		if err != nil {
			fmt.Fprintf(stdout, "%s  the chain view could not answer (%v); asked again next time\n", n.Txid, err)
			continue
		}
		after := time.Unix(int64(n.Expires), 0).Add(officeReclaimAfter) //nolint:gosec // a clock before 2262
		switch {
		case verdict == n.Txid:
			n.Settled = "internalized"
		case verdict != "":
			n.Settled = "spent by " + verdict
		case now.Before(after):
			fmt.Fprintf(stdout, "%s  %d sat to office %s: open; reclaimable after %s\n", n.Txid, n.Satoshis, n.Office, after.UTC().Format(time.RFC3339))
			continue
		case !*yes:
			fmt.Fprintf(stdout, "%s  %d sat: reclaimable now (pass -yes)\n", n.Txid, n.Satoshis)
			continue
		default:
			if pool == nil {
				if _, pool, err = g.signer(ctx); err != nil {
					return err
				}
			}
			if err := reclaimCoin(pool, &n); err != nil {
				return fmt.Errorf("reclaim %s: %w", n.Txid, err)
			}
			n.Settled = "reclaimed"
		}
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

// noticeTx is the payment a record holds.
func noticeTx(n *Notice) (*transaction.Transaction, error) {
	tx, err := funding.Rebuild("", "", n.BeefHex)
	if err != nil {
		return nil, err
	}
	if tx.TxID().String() != n.Txid {
		return nil, errors.New("the BEEF is not the payment named")
	}
	return tx, nil
}

// spentBy is the transaction that spends the payment's inputs, "" when the
// chain view, mempool included, shows every one unspent.
func spentBy(ctx context.Context, spends nodeapi.SpendSource, tx *transaction.Transaction) (string, error) {
	for _, in := range tx.Inputs {
		by, err := spends.Spender(ctx, in.SourceTXID.String(), in.SourceTxOutIndex)
		if err != nil {
			return "", err
		}
		if by != "" {
			return by, nil
		}
	}
	return "", nil
}

// reclaimCoin puts the coin a payment took back in the pool and takes the
// payment's change, which can now never be, out of it.
func reclaimCoin(pool *bwallet.Pool, n *Notice) error {
	if len(n.Taken) == 0 {
		return errors.New("the record names no coin to put back")
	}
	for _, o := range pool.Outputs() {
		if strings.EqualFold(o.TxID, n.Txid) {
			if _, err := pool.Remove(o); err != nil {
				return err
			}
		}
	}
	return pool.ReturnAll(n.Taken)
}
