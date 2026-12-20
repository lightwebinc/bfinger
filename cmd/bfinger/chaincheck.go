package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/bsv-blockchain/go-sdk/transaction"
	"github.com/bsv-blockchain/go-sdk/transaction/chaintracker"

	"github.com/lightwebinc/bcommon/guard"
	"github.com/lightwebinc/bcommon/nodeapi"
	"github.com/lightwebinc/bcommon/resolve"
	"github.com/lightwebinc/bfinger/internal/reader/verify"
)

// ownSource is a node the reader runs or chose: it names the spender of an
// output and serves a mined transaction's proof.
type ownSource interface {
	nodeapi.SpendSource
	nodeapi.ProofSource
	nodeapi.TxSource
}

// ownSpends are the reader's own spend sources: the node the asset key
// names and every asset: entry of the chain view that answers spends. A
// public index (woc:) is never one: what is asked here is whether an
// output was spent, and the outpoint asked about says whose record is being
// read, so the question goes only to a node of the reader's own (ruled
// 2026-12-20, F13). Empty when no node is configured.
func (g *global) ownSpends() []ownSource {
	if g.spends != nil {
		return g.spends
	}
	var out []ownSource
	seen := map[string]bool{}
	add := func(base string) {
		base = strings.TrimRight(strings.TrimSpace(base), "/")
		if base == "" || seen[base] {
			return
		}
		seen[base] = true
		out = append(out, &nodeapi.Asset{Base: base})
	}
	add(g.cfg.Asset)
	for _, item := range strings.Split(g.cfg.Chain, ",") {
		item = strings.TrimSpace(item)
		if m, rest, ok := strings.Cut(item, "="); ok && !strings.Contains(m, ":") {
			if m != "spend" {
				continue
			}
			item = rest
		}
		if u, ok := strings.CutPrefix(item, "asset:"); ok {
			add(u)
		}
	}
	return out
}

// Certificate states, as a lookup reports them (lookupResult.Certificate).
const (
	// certNone is a domain that declares no certifier: the binding of
	// name to key is the domain's word, as it always was.
	certNone = "none"
	// certAbsent is a domain that declares a certifier and an answer that
	// carries no certificate. Read as certNone until certificates are
	// issued (O20).
	certAbsent = "absent"
	// certSigned is a certificate that passed BRC-169 section 4.1 checks 1
	// to 4, whose revocation no node of the reader's own could check.
	certSigned = "signed"
	// certChecked is all five checks, revocation included.
	certChecked = "verified"
)

// checkCertificate checks the handle certificate a resolution answer
// carries, when the domain declares a certifier (metanet.trust), with
// bcommon's resolve.CheckHandleCertificate and the reader's own spend
// sources for its revocation. It returns the certificate's state, and an
// error only for a certificate that is refused: one whose content fails
// (it was served, so it must hold) or whose revocation outpoint is spent.
// An answer with no certificate (absent, null or {}) is not refused, since
// no certificates are issued yet; the state says so.
func (g *global) checkCertificate(ctx context.Context, h *resolve.Handle, m *resolve.Manifest) (string, error) {
	if m == nil || m.Trust == nil || m.Trust.PublicKey == "" {
		return certNone, nil
	}
	// An empty object is a resolver's placeholder, not a certificate.
	c := strings.Join(strings.Fields(string(h.Certificate)), "")
	if c == "" || c == "null" || c == "{}" {
		return certAbsent, nil
	}
	own := g.ownSpends()
	spends := make([]resolve.SpendSource, len(own))
	for i, s := range own {
		spends[i] = s
	}
	err := resolve.CheckHandleCertificate(ctx, h, m, spends...)
	switch {
	case err == nil:
		return certChecked, nil
	case errors.Is(err, resolve.ErrCertificateUnverified):
		return certSigned, nil
	}
	return "", err
}

// killVerdict is what the kill check learned about a carrier's funding
// output.
type killVerdict struct {
	// Killed is a spend by another transaction, mined: final.
	Killed bool
	// Spender is that transaction, mined or not; Pending is one not mined
	// yet.
	Spender string
	Pending bool
	// Height is the block the spender mined in, when Killed.
	Height uint32
	// Detail is one line for the trace.
	Detail string
}

// checkKill asks the reader's own nodes whether the outpoint a carrier
// spends, its funding output, was spent by another transaction, and
// whether that transaction is mined: the owner's kill sweep, final
// (committed-record.md section 3). A carrier is never mined, so any mined
// spender is the sweep. Every source is asked; a mined spend named by any
// of them is a kill. Before it counts, the spender itself is fetched from
// the source that named it and must hash to its txid and spend the funding
// output, and its proof is checked against the reader's own headers. An
// error means the check could not be made, which is not a verdict.
func checkKill(ctx context.Context, sources []ownSource, headers chaintracker.ChainTracker, carrier *transaction.Transaction) (killVerdict, error) {
	var v killVerdict
	if carrier == nil || len(carrier.Inputs) != 1 || carrier.Inputs[0].SourceTXID == nil {
		return v, errors.New("kill check: the carrier has no funding input")
	}
	in := carrier.Inputs[0]
	op := fmt.Sprintf("%s.%d", in.SourceTXID, in.SourceTxOutIndex)
	self := carrier.TxID().String()
	answered := false
	var why []string
	var unsure []error
	for _, s := range sources {
		by, err := s.Spender(ctx, in.SourceTXID.String(), in.SourceTxOutIndex)
		switch {
		case err != nil:
			why = append(why, err.Error())
			continue
		case by == "" || strings.EqualFold(by, self):
			answered = true
			continue
		}
		answered = true
		if err := spends(ctx, s, by, in); err != nil {
			unsure = append(unsure, fmt.Errorf("%s named %s as its spender: %w", op, by, err))
			continue
		}
		v.Spender = by
		_, height, err := nodeapi.Checked{Source: s, Headers: headers}.Proof(ctx, by)
		switch {
		case err == nil:
			v.Killed, v.Pending, v.Height = true, false, height
			v.Detail = fmt.Sprintf("funding output %s swept by %s, mined at height %d", op, by, height)
			return v, nil
		case errors.Is(err, nodeapi.ErrNotMined):
			v.Pending = true
			v.Detail = fmt.Sprintf("funding output %s spent by %s, not mined yet: not final", op, by)
		default:
			unsure = append(unsure, fmt.Errorf("%s spent by %s, whose proof could not be checked: %w", op, by, err))
		}
	}
	if len(unsure) > 0 {
		// A spend was named and whether it is real and final could not be
		// told: neither a kill nor a clean answer.
		return v, fmt.Errorf("kill check: %w", errors.Join(unsure...))
	}
	if !answered {
		if len(why) == 0 {
			return v, errors.New("kill check: no node of your own is configured (asset, or chain asset:URL)")
		}
		return v, fmt.Errorf("kill check: no node could answer for %s: %s", op, strings.Join(why, "; "))
	}
	if v.Detail == "" {
		v.Detail = fmt.Sprintf("funding output %s unspent", op)
	}
	return v, nil
}

// spends checks that the transaction a source named as a spender is one:
// fetched from that source, it hashes to txid and one of its inputs spends
// the outpoint in spends.
func spends(ctx context.Context, s ownSource, txid string, in *transaction.TransactionInput) error {
	raw, err := s.TxRaw(ctx, txid)
	if err != nil {
		return fmt.Errorf("the spender could not be fetched: %w", err)
	}
	tx, err := guard.ParseTransaction(raw, guard.DefaultBound)
	if err != nil {
		return fmt.Errorf("the spender does not parse: %w", err)
	}
	if !strings.EqualFold(tx.TxID().String(), txid) {
		return fmt.Errorf("the transaction served hashes to %s", tx.TxID())
	}
	for _, x := range tx.Inputs {
		if x.SourceTXID != nil && x.SourceTXID.Equal(*in.SourceTXID) && x.SourceTxOutIndex == in.SourceTxOutIndex {
			return nil
		}
	}
	return errors.New("the spender does not spend it")
}

// applyKillCheck runs checkKill for a verified record and turns a final
// sweep into REFUSED-KILLED, on the result the pin is written from too. A
// spend not mined yet is a step and, when stderr is given, a warning.
func applyKillCheck(ctx context.Context, g *global, lr *lookupResult, headers chaintracker.ChainTracker, stderr *os.File) error {
	res := lr.res
	if res == nil || !res.Code.OK() {
		return nil
	}
	if res.Carrier == nil {
		// A verified record always has its carrier; one without is a
		// check that was asked for and could not be made.
		return errors.New("kill check: the verified record has no carrier to check")
	}
	v, err := checkKill(ctx, g.ownSpends(), headers, res.Carrier.Tx)
	if err != nil {
		return err
	}
	if !v.Killed {
		res.Steps = append(res.Steps, verify.Step{Name: "kill", OK: true, Detail: v.Detail})
		lr.Steps = res.Steps
		if v.Pending && stderr != nil {
			fmt.Fprintf(stderr, "warning: %s; once it mines the record is killed\n", v.Detail)
		}
		return nil
	}
	res.Code, res.Reason = verify.RefusedKilled, v.Detail
	res.Steps = append(res.Steps, verify.Step{Name: string(verify.RefusedKilled), OK: false, Detail: v.Detail})
	lr.Code, lr.Reason, lr.Steps = res.Code, res.Reason, res.Steps
	return nil
}

// certTrace is a certificate state in words.
func certTrace(state string) string {
	switch state {
	case certNone:
		return "none: the domain declares no certifier, so the key is the domain's word"
	case certAbsent:
		return "absent: the domain declares a certifier and served no certificate, so the key is the domain's word"
	case certSigned:
		return "signed by the domain's certifier; revocation not checked (no node of your own answered)"
	case certChecked:
		return "verified: signed by the domain's certifier and not revoked"
	}
	return state
}

// certWarning is the one line a lookup prints on standard error when the
// domain declares a certifier and the key it answered is not backed by a
// fully checked certificate: absent, or revocation not checked.
func certWarning(lr *lookupResult) string {
	switch lr.Certificate {
	case certAbsent:
		return lr.Acct + ": the domain declares a certifier and served no handle certificate; the key is the domain's word"
	case certSigned:
		return lr.Acct + ": the handle certificate's revocation was not checked (configure asset, or chain asset:URL)"
	}
	return ""
}
