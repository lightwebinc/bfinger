package main

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/bsv-blockchain/go-bsv-middleware/pkg/middleware"
	"github.com/bsv-blockchain/go-sdk/auth/brc104"
	ec "github.com/bsv-blockchain/go-sdk/primitives/ec"
	"github.com/bsv-blockchain/go-sdk/wallet"
	"github.com/bsv-blockchain/go-wallet-toolbox/pkg/wdk"

	"github.com/lightwebinc/bcommon/walletgate"
	"github.com/lightwebinc/bcommon/wirewallet"
)

// The gate is the wallet's face past loopback (bcommon walletgate and
// wirewallet): TLS 1.3 on a pinned P-384 key, BRC-103 mutual
// authentication over BRC-104 inside it (go-bsv-middleware's auth
// middleware, signing as the wallet's identity key), then one decision per
// call by the policy file, its limits and a receipt log. An
// unauthenticated request, a replayed one and a caller the policy does not
// name are each refused and never reach the wallet; every decision on a
// listed caller is a line in the receipt log before the wallet is asked,
// and refusals before a caller is known are counted and written as one
// line every 30 seconds.

// Files in the home.
const (
	gateCertFile = "gate.crt"
	gateKeyFile  = "gate.key"
	receiptsFile = "receipts.log"
)

// Bounds on what the gate holds for callers it does not know yet.
const (
	// bodyHeadroom is what a request body may carry beyond a call's
	// arguments, for the BRC-104 handshake.
	bodyHeadroom = 64 << 10
	// maxHeaderBytes bounds a request's headers, BRC-104's included.
	maxHeaderBytes = 16 << 10
	// maxInFlight is the requests the gate works on at once; past it a
	// request is answered 503.
	maxInFlight = 64
	// maxInFlightPerIP is the requests one address has worked on at once.
	maxInFlightPerIP = 4
	// maxLargeBodies is the requests with an action-sized body taken at
	// once, from all addresses: the identity header that admits one is not
	// checked until the body is read, so this bounds the memory a forged
	// header can hold.
	maxLargeBodies = 4
	// smallBodyTime and actionBodyTime bound reading a request's body: a
	// call's arguments, and a listed caller's action.
	smallBodyTime  = 20 * time.Second
	actionBodyTime = 60 * time.Second
	// maxConnsPerIP is the connections one address may hold open.
	maxConnsPerIP = 16
	// maxSessions and sessionIdle bound the BRC-103 sessions held.
	maxSessions = 4096
	sessionIdle = 15 * time.Minute
	// tick is how often refusal counts are written, idle sessions dropped
	// and the receipt log's size checked.
	tick = 30 * time.Second
)

// gateSettings are the gate's flags.
type gateSettings struct {
	policy        string
	callTimeout   time.Duration
	receiptsAlarm int64
	receiptsRoll  int64
}

// gate is a served gate and what a client needs to reach it.
type gate struct {
	handler  http.Handler
	srv      *http.Server
	pin      string
	log      *walletgate.Log
	sessions *walletgate.Sessions
	callers  walletgate.Callers
	inFlight sync.WaitGroup
	ipMu     sync.Mutex
	perIP    map[string]int
	set      gateSettings
	logger   *slog.Logger
}

// newGate builds the gate in front of w: the TLS key (made on first use),
// the policy, the receipt log. It listens on nothing yet.
func newGate(w wallet.Interface, self *ec.PublicKey, dir string, set gateSettings, logger *slog.Logger) (*gate, error) {
	if set.policy == "" {
		return nil, errors.New("-gate needs -policy: a gate with no policy would refuse every call")
	}
	if set.callTimeout <= 0 {
		set.callTimeout = walletgate.DefaultCallTimeout
	}
	policy, err := walletgate.LoadPolicy(set.policy)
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
		Wallet:      walletgate.Own(w, beforeBroadcast),
		Self:        self,
		Callers:     policy,
		Decider:     policy,
		Log:         rlog,
		CallTimeout: set.callTimeout,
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
	sessions := walletgate.NewSessions(policy, maxSessions, sessionIdle)
	// The middleware lets a request without BRC-104 headers through with no
	// identity, so that the gate counts it; a request whose headers do not
	// verify, or whose nonce was used, it refuses itself.
	auth := middleware.NewAuth(w,
		middleware.WithAuthAllowUnauthenticated(),
		middleware.WithAuthLogger(logger),
		middleware.WithAuthSessionManager(sessions),
	)
	gt := &gate{pin: pin, log: rlog, sessions: sessions, set: set, logger: logger, callers: policy, perIP: map[string]int{}}
	// The middleware reads a whole body to check its signature, before the
	// gate's own bounds: the body is bounded here first, by the call the
	// path names, and the requests worked on at once are bounded too.
	gt.handler = gt.bounded(auth.HTTPHandler(g))
	gt.srv = &http.Server{
		Handler: gt.handler, TLSConfig: tc, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: actionBodyTime,
		MaxHeaderBytes: maxHeaderBytes,
	}
	return gt, nil
}

// bounded bounds a request before anything reads it: the requests in
// flight, overall and from one address, and the body by what the request
// shows before authentication. A body may be an action's size only when
// the path names createAction or internalizeAction and the BRC-104
// identity header names a caller the policy lists; any other is held to a
// call's size. The middleware checks the header's signature after; this
// only keeps a stranger to the small bound.
func (gt *gate) bounded(next http.Handler) http.Handler {
	slots := make(chan struct{}, maxInFlight)
	large := make(chan struct{}, maxLargeBodies)
	return http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		ip := ipKey(r.RemoteAddr)
		gt.ipMu.Lock()
		if gt.perIP[ip] >= maxInFlightPerIP {
			gt.ipMu.Unlock()
			http.Error(rw, "wallet gate: busy", http.StatusServiceUnavailable)
			return
		}
		gt.perIP[ip]++
		gt.ipMu.Unlock()
		defer func() {
			gt.ipMu.Lock()
			if gt.perIP[ip]--; gt.perIP[ip] <= 0 {
				delete(gt.perIP, ip)
			}
			gt.ipMu.Unlock()
		}()
		select {
		case slots <- struct{}{}:
		default:
			http.Error(rw, "wallet gate: busy", http.StatusServiceUnavailable)
			return
		}
		gt.inFlight.Add(1)
		defer func() { <-slots; gt.inFlight.Done() }()
		limit, within := int64(walletgate.MaxParams), smallBodyTime
		if p := strings.TrimPrefix(r.URL.Path, "/"); r.Method == http.MethodPost && (p == "createAction" || p == "internalizeAction") && gt.listed(r) {
			select {
			case large <- struct{}{}:
				defer func() { <-large }()
				limit, within = walletgate.MaxActionParams, actionBodyTime
			default:
				http.Error(rw, "wallet gate: busy", http.StatusServiceUnavailable)
				return
			}
		}
		_ = http.NewResponseController(rw).SetReadDeadline(time.Now().Add(within))
		r.Body = http.MaxBytesReader(rw, r.Body, limit+bodyHeadroom)
		next.ServeHTTP(rw, r)
	})
}

// listed reports that a request's BRC-104 identity header names a caller
// the policy lists.
func (gt *gate) listed(r *http.Request) bool {
	k, err := ec.PublicKeyFromString(r.Header.Get(brc104.HeaderIdentityKey))
	return err == nil && gt.callers != nil && gt.callers.Known(k)
}

// ipKey is the address a request or connection counts against: an IPv4
// address, or an IPv6 address's /64, which one host is commonly given
// whole.
func ipKey(addr string) string {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		host = addr
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return host
	}
	if v4 := ip.To4(); v4 != nil {
		return v4.String()
	}
	return ip.Mask(net.CIDRMask(64, 128)).String() + "/64"
}

// run does the gate's periodic work until ctx ends: refusal counts written,
// idle sessions dropped, the receipt log's size watched and, when set,
// rolled over.
func (gt *gate) run(ctx context.Context) {
	t := time.NewTicker(tick)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-t.C:
			gt.housekeep(now)
		}
	}
}

func (gt *gate) housekeep(now time.Time) {
	if err := gt.log.Flush(); err != nil {
		gt.logger.Error("gate: refusal counts not recorded", "err", err)
	}
	gt.sessions.Sweep(now)
	size := gt.log.Size()
	if gt.set.receiptsRoll > 0 && size > gt.set.receiptsRoll {
		if err := gt.log.Rotate(); err != nil {
			gt.logger.Error("gate: receipt log not rolled over", "err", err)
		} else {
			gt.logger.Info("gate: receipt log rolled over", "size", size)
			size = gt.log.Size()
		}
	}
	if gt.set.receiptsAlarm > 0 && size > gt.set.receiptsAlarm {
		gt.logger.Warn("gate: receipt log over its alarm size", "size", size, "alarm", gt.set.receiptsAlarm)
	}
}

// drain waits up to the deadline for calls in flight to finish, so their
// done lines are written before the log is closed.
func (gt *gate) drain(deadline time.Duration) {
	done := make(chan struct{})
	go func() { gt.inFlight.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(deadline):
		gt.logger.Error("gate: calls still in flight at shutdown")
	}
}

// beforeBroadcast reports a toolbox createAction error that comes before
// anything was broadcast: only such an error gives the spend back.
func beforeBroadcast(err error) bool {
	return errors.Is(err, wdk.ErrNotEnoughFunds) || errors.Is(err, wdk.ErrUTXOContention)
}

func callerKey(h string) *ec.PublicKey {
	k, err := ec.PublicKeyFromString(h)
	if err != nil {
		return nil
	}
	return k
}

// serve listens on addr and serves the gate until the server is shut down.
func (gt *gate) serve(addr string) error {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	return gt.srv.ServeTLS(&perIP{Listener: ln, max: maxConnsPerIP, n: map[string]int{}}, "", "")
}

// perIP is a listener that closes a connection from an address that
// already holds max.
type perIP struct {
	net.Listener
	max int
	mu  sync.Mutex
	n   map[string]int
}

func (l *perIP) Accept() (net.Conn, error) {
	for {
		c, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		host := ipKey(c.RemoteAddr().String())
		l.mu.Lock()
		if l.n[host] >= l.max {
			l.mu.Unlock()
			_ = c.Close()
			continue
		}
		l.n[host]++
		l.mu.Unlock()
		return &countedConn{Conn: c, release: func() {
			l.mu.Lock()
			if l.n[host]--; l.n[host] <= 0 {
				delete(l.n, host)
			}
			l.mu.Unlock()
		}}, nil
	}
}

type countedConn struct {
	net.Conn
	once    sync.Once
	release func()
}

func (c *countedConn) Close() error {
	c.once.Do(c.release)
	return c.Conn.Close()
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
