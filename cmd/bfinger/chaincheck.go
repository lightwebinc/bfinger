package main

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/bsv-blockchain/go-sdk/transaction"
	"github.com/bsv-blockchain/go-sdk/transaction/chaintracker"

	"github.com/lightwebinc/bcommon/nodeapi"
	"github.com/lightwebinc/bcommon/resolve"
	"github.com/lightwebinc/bfinger/internal/reader/verify"
)

// ownSource is a node the reader runs or chose: it names the spender of an
// output and serves a mined transaction's proof.
type ownSource interface {
	nodeapi.SpendSource
	nodeapi.ProofSource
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
	// Spender is that transaction, mined or not.
	Spender string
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
// of them is a kill. The spender's proof is checked against the reader's
// own headers before it counts. An error means no source could answer: the
// reader asked for the check and it could not be made, which is not a
// verdict.
func checkKill(ctx context.Context, sources []ownSource, headers chaintracker.ChainTracker, carrier *transaction.Transaction) (killVerdict, error) {
	var v killVerdict
	if carrier == nil || len(carrier.Inputs) != 1 || carrier.Inputs[0].SourceTXID == nil {
		return v, errors.New("kill check: the carrier has no funding input")
	}
	in := carrier.Inputs[0]
	op := fmt.Sprintf("%s.%d", in.SourceTXID, in.SourceTxOutIndex)
	self := carrier.TxID().String()
	answered := false
	var why, unsure []string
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
		v.Spender = by
		_, height, err := nodeapi.Checked{Source: s, Headers: headers}.Proof(ctx, by)
		switch {
		case err == nil:
			v.Killed, v.Height = true, height
			v.Detail = fmt.Sprintf("funding output %s swept by %s, mined at height %d", op, by, height)
			return v, nil
		case errors.Is(err, nodeapi.ErrNotMined):
			v.Detail = fmt.Sprintf("funding output %s spent by %s, not mined yet: not final", op, by)
		default:
			unsure = append(unsure, fmt.Sprintf("%s spent by %s, whose proof could not be checked: %v", op, by, err))
		}
	}
	if len(unsure) > 0 {
		// A spend was named and whether it is final could not be told:
		// neither a kill nor a clean answer.
		return v, fmt.Errorf("kill check: %s", strings.Join(unsure, "; "))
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

// applyKillCheck runs checkKill for a verified record and turns a final
// sweep into REFUSED-KILLED, on the result the pin is written from too.
func applyKillCheck(ctx context.Context, g *global, lr *lookupResult, headers chaintracker.ChainTracker) error {
	res := lr.res
	if res == nil || !res.Code.OK() || res.Carrier == nil {
		return nil
	}
	v, err := checkKill(ctx, g.ownSpends(), headers, res.Carrier.Tx)
	if err != nil {
		return err
	}
	if !v.Killed {
		res.Steps = append(res.Steps, verify.Step{Name: "kill", OK: true, Detail: v.Detail})
		lr.Steps = res.Steps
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
