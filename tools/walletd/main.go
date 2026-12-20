// Command walletd runs a BRC-100 wallet from the BSV wallet toolbox and serves
// it over the wallet wire on loopback, so that bfinger (wallet = wire) signs,
// funds and broadcasts through a real wallet rather than its own key.
//
// It is a separate module on purpose: the toolbox brings a dependency tree the
// command itself must not carry, and the wire is the only thing the two share.
package main

import (
	"context"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	ec "github.com/bsv-blockchain/go-sdk/primitives/ec"
	sdk "github.com/bsv-blockchain/go-sdk/wallet"
	"github.com/bsv-blockchain/go-wallet-toolbox/pkg/defs"
	"github.com/bsv-blockchain/go-wallet-toolbox/pkg/infra"
	"github.com/bsv-blockchain/go-wallet-toolbox/pkg/monitor"
	"github.com/bsv-blockchain/go-wallet-toolbox/pkg/services"
	"github.com/bsv-blockchain/go-wallet-toolbox/pkg/storage"
	"github.com/bsv-blockchain/go-wallet-toolbox/pkg/wallet"
	"github.com/bsv-blockchain/go-wallet-toolbox/pkg/wdk"

	"github.com/lightwebinc/bcommon/homelock"
	"github.com/lightwebinc/bcommon/walletgate"
	"github.com/lightwebinc/bcommon/wirewallet"
)

func main() {
	dir := flag.String("dir", defaultDir(), "state directory: the key file and the SQLite storage")
	listen := flag.String("listen", "127.0.0.1:3301", "loopback address to serve the wire on")
	network := flag.String("network", "main", "main | test | ttn | tstn")
	arcade := flag.String("arcade", "", "tstn: the Arcade base URL (sets TSTN_ARCADE_URL)")
	chaintracks := flag.String("chaintracks", "", "tstn: the chaintracks base URL without /v2 (sets TSTN_CHAINTRACKS_URL; default <arcade>/chaintracks)")
	jsonListen := flag.String("json", "", "loopback address to serve the BRC-100 HTTP JSON interface on as well (a desktop wallet's: 127.0.0.1:3321); none by default")
	gateListen := flag.String("gate", "", "address to serve the gate on: TLS with a pinned P-384 key and BRC-103 authentication, each call decided by -policy and written to <dir>/receipts.log; none by default")
	policy := flag.String("policy", "", "the gate's policy file: the caller keys, the permissions each holds, and their limits")
	callTimeout := flag.Duration("call-timeout", walletgate.DefaultCallTimeout, "how long the gate waits on the wallet for one call")
	receiptsAlarm := flag.Int64("receipts-alarm", 1<<30, "log a warning each 30 s while the gate's receipt log is over this many bytes; 0 for none")
	receiptsRotate := flag.Int64("receipts-rotate", 0, "roll the gate's receipt log over to receipts.log.<seq> past this many bytes, carrying the chain and the day's spend; 0 never")
	takeLease := flag.Bool("take-lease", false, "take the home's lease from another host: only when nothing there uses it any more")
	hostID := flag.String("host-id", "", "this host's identity for the home's lease, for a host with none that lasts (a container)")
	newCaller := flag.String("new-caller-key", "", "write a new caller key to this file (mode 0600), print its public key for a gate's policy, and exit")
	flag.Parse()
	if *newCaller != "" {
		pub, err := wirewallet.NewCallerKey(*newCaller)
		if err != nil {
			fmt.Fprintln(os.Stderr, "walletd:", err)
			os.Exit(1)
		}
		fmt.Println(hex.EncodeToString(pub.Compressed()))
		return
	}
	o := options{dir: *dir, listen: *listen, jsonListen: *jsonListen, gateListen: *gateListen,
		gate:    gateSettings{policy: *policy, callTimeout: *callTimeout, receiptsAlarm: *receiptsAlarm, receiptsRoll: *receiptsRotate},
		network: *network, arcade: *arcade, chaintracks: *chaintracks, takeLease: *takeLease, hostID: *hostID}
	if err := run(o); err != nil {
		fmt.Fprintln(os.Stderr, "walletd:", err)
		os.Exit(1)
	}
}

func defaultDir() string {
	if h, err := os.UserHomeDir(); err == nil {
		return filepath.Join(h, ".bfinger-walletd")
	}
	return ".bfinger-walletd"
}

// readTimeout bounds reading one request, its body included: a caller that
// sends slowly holds a connection no longer than this.
const readTimeout = 2 * time.Minute

// checkLoopback holds a listen address to loopback.
func checkLoopback(flagName, addr string) error {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("-%s wants host:port", flagName)
	}
	if ip := net.ParseIP(host); host != "localhost" && (ip == nil || !ip.IsLoopback()) {
		return fmt.Errorf("-%s %w", flagName, errNotLoopback)
	}
	return nil
}

// options are walletd's settings.
type options struct {
	dir, listen, jsonListen, gateListen string
	gate                                gateSettings
	network, arcade, chaintracks        string
	takeLease                           bool
	hostID                              string
}

func run(o options) error {
	dir, listen, jsonListen, network, arcade, chaintracks := o.dir, o.listen, o.jsonListen, o.network, o.arcade, o.chaintracks
	if err := checkLoopback("listen", listen); err != nil {
		return err
	}
	if jsonListen != "" {
		if err := checkLoopback("json", jsonListen); err != nil {
			return err
		}
	}
	if o.gateListen != "" {
		if _, _, err := net.SplitHostPort(o.gateListen); err != nil {
			return errors.New("-gate wants host:port")
		}
	}
	if arcade != "" {
		_ = os.Setenv(defs.EnvTstnArcadeURL, arcade)
	}
	if chaintracks != "" {
		_ = os.Setenv(defs.EnvTstnChaintracksURL, chaintracks)
	}
	chain, err := defs.ParseBSVNetworkStr(network)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	// The home holds the root key and the wallet's record of its coin: one
	// process on one host at a time, or two would spend the same outputs.
	// The flock keeps a second walletd on this host out; the lease, a
	// walletd on another host that shares the directory.
	unlock, err := homelock.Lock(context.Background(), dir, homelock.Options{TakeLease: o.takeLease, Override: "-take-lease", HostID: o.hostID})
	if err != nil {
		return fmt.Errorf("home %s: %w", dir, err)
	}
	defer unlock()
	keyHex, err := loadOrCreateKey(filepath.Join(dir, "key.hex"))
	if err != nil {
		return err
	}
	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()

	cfg := infra.Defaults()
	cfg.BSVNetwork = chain
	cfg.Services = defs.DefaultServicesConfig(chain)
	cfg.ServerPrivateKey = keyHex
	cfg.DBConfig.SQLite.ConnectionString = filepath.Join(dir, "wallet.sqlite")
	if err := cfg.Services.Validate(); err != nil {
		return fmt.Errorf("services for %s: %w", chain, err)
	}
	storageIdentity, err := wdk.IdentityKey(cfg.ServerPrivateKey)
	if err != nil {
		return err
	}
	svc := services.New(logger, cfg.Services)
	opts := append(infra.GORMProviderOptionsFromConfig(&cfg),
		storage.WithLogger(logger),
		storage.WithBackgroundBroadcasterContext(ctx),
	)
	store, err := storage.NewGORMProvider(chain, svc, opts...)
	if err != nil {
		return fmt.Errorf("storage: %w", err)
	}
	if _, err := store.Migrate(ctx, cfg.Name, storageIdentity); err != nil {
		return fmt.Errorf("migrate: %w", err)
	}
	var mon *monitor.Daemon
	if cfg.Monitor.Enabled {
		mon, err = monitor.NewDaemonWithGORMLocker(ctx, logger, store, store.Database.DB)
		if err != nil {
			return fmt.Errorf("monitor: %w", err)
		}
		if err := mon.Start(ctx, cfg.Monitor.Tasks.EnabledTasks()); err != nil {
			return fmt.Errorf("monitor: %w", err)
		}
	}
	defer func() {
		// ctx is already cancelled by the signal that brought us here.
		stop, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if mon != nil {
			_ = mon.Stop(stop)
		}
		store.Stop(stop)
	}()

	// The wallet takes the services its storage has: without them it
	// cannot answer getHeight or getHeaderForHeight.
	w, err := wallet.NewWithStorageFactory(chain, keyHex, func(sdk.Interface) (wdk.WalletStorageProvider, func(), error) {
		return store, func() {}, nil
	}, wallet.WithServices(svc))
	if err != nil {
		return fmt.Errorf("wallet: %w", err)
	}
	defer w.Close()

	id, err := w.GetPublicKey(ctx, sdk.GetPublicKeyArgs{IdentityKey: true}, "walletd")
	if err != nil {
		return fmt.Errorf("identity: %w", err)
	}
	fmt.Printf("walletd: %s wallet, identity %s, serving the wire on http://%s\n", chain, hex.EncodeToString(id.PublicKey.Compressed()), listen)

	srvs := []*http.Server{{Addr: listen, Handler: serve(w, portOf(listen)), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: readTimeout}}
	if jsonListen != "" {
		fmt.Printf("walletd: serving the JSON interface on json+http://%s\n", jsonListen)
		srvs = append(srvs, &http.Server{Addr: jsonListen, Handler: serveJSON(w, portOf(jsonListen)), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: readTimeout})
	}
	var gt *gate
	if o.gateListen != "" {
		gt, err = newGate(w, id.PublicKey, dir, o.gate, logger)
		if err != nil {
			return fmt.Errorf("gate: %w", err)
		}
		defer func() { _ = gt.log.Close() }()
		fmt.Printf("walletd: serving the gate on auth+https://%s/?identity=%s&key=CALLER_KEY_FILE#%s\n", o.gateListen, hex.EncodeToString(id.PublicKey.Compressed()), gt.pin)
		srvs = append(srvs, gt.srv)
	}
	errs := make(chan error, len(srvs))
	for _, srv := range srvs {
		if gt != nil && srv == gt.srv {
			go func() { errs <- gt.serve(o.gateListen) }()
			continue
		}
		go func() { errs <- srv.ListenAndServe() }()
	}
	if gt != nil {
		go gt.run(ctx)
	}
	// The first server to stop, or the signal, stops them all.
	var first error
	select {
	case <-ctx.Done():
	case first = <-errs:
	}
	shutdown, c := context.WithTimeout(context.Background(), 2*time.Second)
	defer c()
	for _, srv := range srvs {
		if gt != nil && srv == gt.srv {
			continue
		}
		_ = srv.Shutdown(shutdown)
	}
	if gt != nil {
		// A call the gate recorded runs to its end and its done line is
		// written before the log is closed.
		grace := o.gate.callTimeout + 5*time.Second
		gs, gc := context.WithTimeout(context.Background(), grace)
		_ = gt.srv.Shutdown(gs)
		gc()
		gt.drain(grace)
	}
	if first != nil && !errors.Is(first, http.ErrServerClosed) {
		return first
	}
	return nil
}

// loadOrCreateKey reads the root private key as hex, creating one at 0600
// when the file does not exist. The key never leaves this process.
func loadOrCreateKey(path string) (string, error) {
	raw, err := wirewallet.ReadOwnedFile(path, 4096, 0o077)
	if err == nil {
		k := string(raw)
		for len(k) > 0 && (k[len(k)-1] == '\n' || k[len(k)-1] == ' ') {
			k = k[:len(k)-1]
		}
		if _, err := hex.DecodeString(k); err != nil || len(k) != 64 {
			return "", fmt.Errorf("%s: not 64 hex characters", path)
		}
		return k, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	priv, err := ec.NewPrivateKey()
	if err != nil {
		return "", err
	}
	k := hex.EncodeToString(priv.Serialize())
	if err := os.WriteFile(path, []byte(k+"\n"), 0o600); err != nil {
		return "", err
	}
	return k, nil
}
