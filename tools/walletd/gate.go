package main

import (
	"crypto/tls"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/bsv-blockchain/go-bsv-middleware/pkg/middleware"
	ec "github.com/bsv-blockchain/go-sdk/primitives/ec"
	"github.com/bsv-blockchain/go-sdk/wallet"

	"github.com/lightwebinc/bcommon/walletgate"
	"github.com/lightwebinc/bcommon/wirewallet"
)

// The gate is the wallet's face past loopback (bcommon walletgate and
// wirewallet): TLS 1.3 on a pinned P-384 key, BRC-103 mutual
// authentication over BRC-104 inside it (go-bsv-middleware's auth
// middleware, signing as the wallet's identity key), then one decision per
// call by the policy file, its ceilings and a receipt log. An
// unauthenticated request, a replayed one and a caller the policy does not
// name are each refused; the last two never reach the wallet, and every
// decision is a line in the receipt log before the wallet is asked.

// Files in the home.
const (
	gateCertFile = "gate.crt"
	gateKeyFile  = "gate.key"
	receiptsFile = "receipts.log"
)

// gate is a served gate and what a client needs to reach it.
type gate struct {
	handler http.Handler
	srv     *http.Server
	pin     string
	log     *walletgate.Log
}

// newGate builds the gate in front of w: the TLS key (made on first use),
// the policy, the receipt log. It listens on nothing yet.
func newGate(w wallet.Interface, dir, policyPath string, logger *slog.Logger) (*gate, error) {
	if policyPath == "" {
		return nil, errors.New("-gate needs -policy: a gate with no policy would refuse every call")
	}
	policy, err := walletgate.LoadPolicy(policyPath)
	if err != nil {
		return nil, err
	}
	cert, pin, err := gateCertificate(dir)
	if err != nil {
		return nil, err
	}
	tc, err := wirewallet.ServerTLS(cert)
	if err != nil {
		return nil, err
	}
	rlog, err := walletgate.OpenLog(filepath.Join(dir, receiptsFile), nil)
	if err != nil {
		return nil, fmt.Errorf("receipts: %w", err)
	}
	g := &walletgate.Gate{
		Wallet:   w,
		Decider:  policy,
		Ceilings: policy,
		Log:      rlog,
		Identity: func(r *http.Request) (*ec.PublicKey, error) {
			return middleware.ShouldGetAuthenticatedIdentity(r.Context())
		},
		Notify: func(rc walletgate.Receipt, err error) {
			if err != nil {
				logger.Error("gate: not recorded; refused", "call", rc.Call, "caller", rc.Caller, "err", err)
				return
			}
			logger.Info("gate: refused", "call", rc.Call, "caller", rc.Caller, "name", policy.Name(callerKey(rc.Caller)), "reason", rc.Reason, "receipt", rc.Seq)
		},
	}
	// The middleware lets a request without BRC-104 headers through with no
	// identity, so that the gate refuses it with a receipt; a request whose
	// headers do not verify, or whose nonce was used, it refuses itself.
	auth := middleware.NewAuth(w,
		middleware.WithAuthAllowUnauthenticated(),
		middleware.WithAuthLogger(logger),
	)
	// One middleware, so one session manager and one record of used nonces.
	// The middleware reads a whole body to check its signature, before the
	// gate's own bounds: the body is bounded here first, at the largest call
	// the gate takes and room for the headers BRC-104 carries in it.
	h := http.MaxBytesHandler(auth.HTTPHandler(g), walletgate.MaxActionParams+1<<20)
	return &gate{
		handler: h,
		srv:     &http.Server{Handler: h, TLSConfig: tc, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: readTimeout},
		pin:     pin,
		log:     rlog,
	}, nil
}

func callerKey(h string) *ec.PublicKey {
	k, err := ec.PublicKeyFromString(h)
	if err != nil {
		return nil
	}
	return k
}

// serve listens on addr and serves the gate until the server is shut down.
func (g *gate) serve(addr string) error {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	return g.srv.ServeTLS(ln, "", "")
}

// gateCertificate loads the gate's TLS key from the home, making it on
// first use: ECDSA P-384, the key at 0600.
func gateCertificate(dir string) (tls.Certificate, string, error) {
	cf, kf := filepath.Join(dir, gateCertFile), filepath.Join(dir, gateKeyFile)
	if _, err := os.Stat(kf); errors.Is(err, os.ErrNotExist) {
		c, k, err := wirewallet.NewGateCertificate()
		if err != nil {
			return tls.Certificate{}, "", err
		}
		if err := writeNew(kf, k, 0o600); err != nil {
			return tls.Certificate{}, "", err
		}
		if err := writeNew(cf, c, 0o644); err != nil {
			return tls.Certificate{}, "", err
		}
	}
	return wirewallet.LoadGateCertificate(cf, kf)
}

func writeNew(path string, b []byte, mode os.FileMode) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return err
	}
	if _, err := f.Write(b); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}
