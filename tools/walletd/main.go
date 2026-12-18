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
)

func main() {
	dir := flag.String("dir", defaultDir(), "state directory: the key file and the SQLite storage")
	listen := flag.String("listen", "127.0.0.1:3301", "loopback address to serve the wire on")
	network := flag.String("network", "main", "main | test | ttn | tstn")
	arcade := flag.String("arcade", "", "tstn: the Arcade base URL (sets TSTN_ARCADE_URL)")
	chaintracks := flag.String("chaintracks", "", "tstn: the chaintracks base URL without /v2 (sets TSTN_CHAINTRACKS_URL; default <arcade>/chaintracks)")
	jsonListen := flag.String("json", "", "loopback address to serve the BRC-100 HTTP JSON interface on as well (a desktop wallet's: 127.0.0.1:3321); none by default")
	flag.Parse()
	if err := run(*dir, *listen, *jsonListen, *network, *arcade, *chaintracks); err != nil {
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

func run(dir, listen, jsonListen, network, arcade, chaintracks string) error {
	if err := checkLoopback("listen", listen); err != nil {
		return err
	}
	if jsonListen != "" {
		if err := checkLoopback("json", jsonListen); err != nil {
			return err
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
	errs := make(chan error, len(srvs))
	for _, srv := range srvs {
		go func() { errs <- srv.ListenAndServe() }()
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
		_ = srv.Shutdown(shutdown)
	}
	if first != nil && !errors.Is(first, http.ErrServerClosed) {
		return first
	}
	return nil
}

// loadOrCreateKey reads the root private key as hex, creating one at 0600
// when the file does not exist. The key never leaves this process.
func loadOrCreateKey(path string) (string, error) {
	raw, err := os.ReadFile(path)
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
