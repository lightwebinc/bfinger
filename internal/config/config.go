// Package config resolves bfinger's settings: flags, then BFINGER_* in the
// environment, then the config file, then the built-in default.
//
// The overlay addresses have NO default: the host (the domain's manifest
// names it) and the facade. The header source, the chain view and the
// settlement leg default, on mainnet and testnet, to the public services that
// need no node (WhatsOnChain headers checked for their proof of work,
// WhatsOnChain's chain view, GorillaPool's arcade); regtest has no default
// header source, so a missing value there is a usage error. A node is an
// option for all three.
package config

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/lightwebinc/bcommon/feepolicy"
	"github.com/lightwebinc/bcommon/jsonwallet"
	"github.com/lightwebinc/bcommon/mint"
	"github.com/lightwebinc/bcommon/wirewallet"
)

// Config is the resolved settings.
type Config struct {
	// Home is the state directory: known_keys, identity, pool, journal, state.
	Home string
	// HostID is this host's identity for the home's lease, for a host with
	// no lasting identity of its own (a container): a value that stays the
	// same across restarts. Empty uses what the system reports.
	HostID string
	// HostIDFile is the config file that set host_id, empty when no file
	// did. CheckHostID refuses one inside the home.
	HostIDFile string
	// Host is the overlay host base URL for lookups. Empty means resolve it
	// from the domain's manifest (BRC-180).
	Host string
	// HeaderURL is the header source: woc:main, woc:test, chaintracks:URL, or
	// a bridge's header read API base. Empty resolves to WhatsOnChain on the
	// network (woc:main, woc:test; see DefaultHeaderURL); regtest has none.
	HeaderURL string
	// Network is the chain: "main" (the default), "test" or "regtest" (any
	// private chain). It sets the proof-of-work floor a header must meet.
	Network string
	// Facade is the bridge facade base URL for publishing objects.
	Facade string
	// MessageBox is the BRC-33 message box server private store deliveries
	// are sent through and taken from. Empty: deliveries are files.
	MessageBox string
	// BorgHosts is the borg hosts a group's organization is read from,
	// comma separated: grant to a group, and open of a group release.
	BorgHosts string
	// Settle is the settlement leg, as publish.ParseSettler reads it:
	// "arcade:main", "arcade:test" or "arcade:<url>" for an arcade
	// installation, "arc:<url>" for an ARC one, "rpc:<url>" for a node with
	// an acknowledgement, or "tcp:<host:port>" for the bare-EF ingress.
	// Empty is the network's public arcade (publish.DefaultSettle).
	Settle string
	// ArcadeKey is the bearer token for an arcade installation that wants
	// one. Only sent to the arcade URL in Settle.
	ArcadeKey string
	// Proofs is "wait" (a transition returns once its state token is mined
	// and proven) or "async" (it returns once the network has accepted the
	// token, and the proof is collected by a later command). Async needs a
	// settlement leg that answers, which the bare-EF ingress does not.
	Proofs string
	// Chain is the chain view transactions, proofs and spends are read
	// from, as nodeapi.ParseChain reads it: "woc:main", "woc:test",
	// "asset:<url>" (a node), or a comma-separated list. Empty is Asset's
	// node when one is configured, else WhatsOnChain on this network.
	Chain string
	// WoCKey is a WhatsOnChain API key, for a rate above the free one.
	WoCKey string
	// RPC and Asset are a node's endpoints: coinbase funding (regtest) and,
	// for Asset, the chain view when Chain is unset ("asset:<Asset>").
	RPC   string
	Asset string
	// RPCUser and RPCPass are the node's basic-auth credentials.
	RPCUser string
	RPCPass string
	// Topic is the topic both objects are published to.
	Topic string
	// KnownKeys is the pin store path.
	KnownKeys string
	Timeout   time.Duration
	// Quorum is how many hosts must answer identically; 1 asks one host.
	Quorum int
	// PrivateHosts lets a name's domain resolve to an address that is not
	// public (a lab, an intranet). Off, name resolution connects to public
	// addresses only.
	PrivateHosts bool
	// Originator is the BRC-100 originator string presented to the wallet.
	Originator string
	// Wallet is "embedded" (bfinger's own key and coin) or "wire" (a BRC-100
	// wallet reached over the wallet wire at WalletURL).
	Wallet string
	// WalletURL is the wallet's base URL, loopback only: http:// for the
	// wallet wire, json+http:// for a desktop wallet's JSON interface.
	WalletURL string
	// Funding is "home" (fees come from the coin in this home, and bfinger
	// settles) or "wallet" (the wire wallet funds, signs and broadcasts
	// every mined transaction through its action flow).
	Funding string
	// FundUnmined is "accept" (fund -beef takes a payment not mined yet
	// whose parents are proven, held until its proof arrives) or "refuse".
	FundUnmined string
	// Fee is the miner fee configuration, over mint.DefaultFees.
	Fee feepolicy.Config
}

// Defaults are the built-in values for the keys that have one.
func Defaults() Config {
	home := ".bfinger"
	if h, err := os.UserHomeDir(); err == nil {
		home = filepath.Join(h, ".bfinger")
	}
	return Config{
		Home:        home,
		Network:     "main",
		Topic:       "tm_finger",
		KnownKeys:   filepath.Join(home, "known_keys"),
		Timeout:     15 * time.Second,
		Quorum:      1,
		Originator:  "bfinger",
		Wallet:      "embedded",
		WalletURL:   "http://127.0.0.1:3301",
		Funding:     "home",
		Proofs:      "wait",
		FundUnmined: "accept",
		RPCUser:     "bitcoin",
		RPCPass:     "bitcoin",
	}
}

// Keys is the file grammar's key list, with the field each sets. A key not
// in it is an error: a misspelt key that was silently ignored would leave a
// setting at its default with no sign that the file was ever read.
var Keys = []string{"home", "host_id", "host", "header_url", "network", "facade", "settle", "rpc", "rpc_user", "rpc_pass", "asset", "topic", "known_keys", "timeout", "quorum", "originator", "wallet", "wallet_url", "funding", "proofs", "arcade_key",
	"chain", "woc_key", "fund_unmined", "private_hosts", "fee_rate", "fee_source", "fee_floor", "fee_dust", "fee_min_rate", "fee_max_rate", "fee_max_tx", "fee_policy_urls", "messagebox", "borg_hosts"}

// DefaultHeaderURL is the header source used when none is set: the public
// WhatsOnChain service for main and test, and none for regtest (a private
// chain has no public header service).
func DefaultHeaderURL(network string) string {
	switch network {
	case "main":
		return "woc:main"
	case "test":
		return "woc:test"
	}
	return ""
}

// Resolve fills the settings whose default depends on others: an unset
// header_url becomes DefaultHeaderURL(Network). Call it once, after the file,
// environment and flags are applied, so an explicit header_url wins.
func (c Config) Resolve() Config {
	if c.HeaderURL == "" {
		c.HeaderURL = DefaultHeaderURL(c.Network)
	}
	return c
}

// ErrUnknownKey reports a key the grammar does not define.
var ErrUnknownKey = errors.New("config: unknown key")

// Path is the config file location: -config, else $BFINGER_HOME/config, else
// $XDG_CONFIG_HOME/bfinger/config, else ~/.bfinger/config.
func Path(flagPath string) string {
	if flagPath != "" {
		return flagPath
	}
	if h := os.Getenv("BFINGER_HOME"); h != "" {
		return filepath.Join(h, "config")
	}
	if x := os.Getenv("XDG_CONFIG_HOME"); x != "" {
		return filepath.Join(x, "bfinger", "config")
	}
	return filepath.Join(Defaults().Home, "config")
}

// Parse reads the key = value grammar: one setting per line, '#' comments,
// blank lines ignored.
func Parse(r io.Reader) (map[string]string, error) {
	out := map[string]string{}
	sc := bufio.NewScanner(r)
	line := 0
	for sc.Scan() {
		line++
		t := strings.TrimSpace(sc.Text())
		if t == "" || strings.HasPrefix(t, "#") {
			continue
		}
		k, v, ok := strings.Cut(t, "=")
		if !ok {
			return nil, fmt.Errorf("config line %d: not key = value", line)
		}
		k, v = strings.TrimSpace(k), strings.TrimSpace(v)
		if !known(k) {
			return nil, fmt.Errorf("%w: line %d: %q", ErrUnknownKey, line, k)
		}
		out[k] = v
	}
	return out, sc.Err()
}

func known(k string) bool {
	for _, x := range Keys {
		if x == k {
			return true
		}
	}
	return false
}

// Load resolves the file (missing is fine) and the environment over the
// defaults. Flags are applied by the caller afterwards, because only the
// caller knows which flags were actually set.
func Load(path string, getenv func(string) string) (Config, error) {
	c := Defaults()
	vals := map[string]string{}
	if f, err := os.Open(path); err == nil {
		defer f.Close()
		vals, err = Parse(f)
		if err != nil {
			return c, fmt.Errorf("%s: %w", path, err)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return c, err
	}
	_, fromFile := vals["host_id"]
	for _, k := range Keys {
		if v := getenv("BFINGER_" + strings.ToUpper(k)); v != "" {
			vals[k] = v
			if k == "host_id" {
				fromFile = false
			}
		}
	}
	if fromFile {
		// Only the value used is checked: one the environment replaced
		// is not.
		c.HostIDFile = path
	}
	return c.apply(vals)
}

// ErrHostIDInHome is a host_id read from a config file inside the home.
var ErrHostIDInHome = errors.New("config: host_id is set in a config file inside the home")

// CheckHostID refuses a host_id read from a config file inside the home.
// That file moves with the home, so every host that took the home would
// carry the same host_id, read as one host, and the home's lease would
// refuse none of them. Call it once the home is final (after flags).
func (c Config) CheckHostID() error {
	if c.HostIDFile == "" || !inside(c.HostIDFile, c.Home) {
		return nil
	}
	return fmt.Errorf("%w: %s sets host_id, and it moves with the home %s, so every host that takes the home would read as one and its lease would refuse none of them. Remove host_id from it and set it with BFINGER_HOST_ID or -host-id, or in a config file outside the home (-config)",
		ErrHostIDInHome, c.HostIDFile, c.Home)
}

// inside reports whether path is dir or below it, symbolic links resolved
// where they can be.
func inside(path, dir string) bool {
	abs := func(p string) string {
		if a, err := filepath.Abs(p); err == nil {
			p = a
		}
		if r, err := filepath.EvalSymlinks(p); err == nil {
			p = r
		}
		return filepath.Clean(p)
	}
	rel, err := filepath.Rel(abs(dir), abs(path))
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// Apply sets the given keys, the same way for a file, the environment or
// flags, so all three agree on parsing.
// A host_id given here replaces the file's, so the file's is no longer
// the one used and CheckHostID has nothing to refuse.
func (c Config) Apply(vals map[string]string) (Config, error) {
	if _, set := vals["host_id"]; set {
		c.HostIDFile = ""
	}
	return c.apply(vals)
}

func (c Config) apply(vals map[string]string) (Config, error) {
	for k, v := range vals {
		switch k {
		case "host_id":
			c.HostID = v
		case "home":
			c.Home = v
			if _, set := vals["known_keys"]; !set {
				c.KnownKeys = filepath.Join(v, "known_keys")
			}
		case "host":
			c.Host = v
		case "header_url":
			c.HeaderURL = v
		case "network":
			if v != "main" && v != "test" && v != "regtest" {
				return c, fmt.Errorf("config: network must be main, test or regtest, got %q", v)
			}
			c.Network = v
		case "facade":
			c.Facade = v
		case "messagebox":
			c.MessageBox = v
		case "borg_hosts":
			c.BorgHosts = v
		case "settle":
			c.Settle = v
		case "rpc":
			c.RPC = v
		case "rpc_user":
			c.RPCUser = v
		case "rpc_pass":
			c.RPCPass = v
		case "asset":
			c.Asset = v
		case "topic":
			c.Topic = v
		case "known_keys":
			c.KnownKeys = v
		case "originator":
			c.Originator = v
		case "wallet":
			if v != "embedded" && v != "wire" {
				return c, fmt.Errorf("config: wallet must be embedded or wire, got %q", v)
			}
			c.Wallet = v
		case "wallet_url":
			// http (the wallet wire) or json+http (a desktop wallet's
			// JSON interface), loopback only.
			// No userinfo: a name or secret in the URL is refused here,
			// not first at dial. auth+https (a gated remote wallet) is
			// not taken yet.
			bare := strings.TrimPrefix(v, jsonwallet.Scheme)
			if err := wirewallet.CheckURL(bare); err != nil {
				return c, fmt.Errorf("config: wallet_url: %w", err)
			}
			if u, err := url.Parse(bare); err != nil || u.User != nil {
				return c, fmt.Errorf("config: wallet_url: no user information allowed")
			}
			c.WalletURL = v
		case "funding":
			if v != "home" && v != "wallet" {
				return c, fmt.Errorf("config: funding must be home or wallet, got %q", v)
			}
			c.Funding = v
		case "proofs":
			if v != "wait" && v != "async" {
				return c, fmt.Errorf("config: proofs must be wait or async, got %q", v)
			}
			c.Proofs = v
		case "arcade_key":
			c.ArcadeKey = v
		case "chain":
			c.Chain = v
		case "woc_key":
			c.WoCKey = v
		case "fund_unmined":
			if v != "accept" && v != "refuse" {
				return c, fmt.Errorf("config: fund_unmined must be accept or refuse, got %q", v)
			}
			c.FundUnmined = v
		case "private_hosts":
			if v != "true" && v != "false" {
				return c, fmt.Errorf("config: private_hosts must be true or false, got %q", v)
			}
			c.PrivateHosts = v == "true"
		case "fee_rate", "fee_min_rate", "fee_max_rate":
			r, err := mint.ParseRate(v)
			if err != nil || r.Sats == 0 {
				return c, fmt.Errorf("config: %s %q is not SATS/BYTES with both at least 1, such as 100/1000", k, v)
			}
			switch k {
			case "fee_rate":
				c.Fee.Rate = &r
			case "fee_min_rate":
				c.Fee.MinRate = &r
			default:
				c.Fee.MaxRate = &r
			}
		case "fee_source":
			if v != feepolicy.SourceStatic && v != feepolicy.SourceARC {
				return c, fmt.Errorf("config: fee_source must be static or arc, got %q", v)
			}
			c.Fee.Source = v
		case "fee_floor", "fee_dust", "fee_max_tx":
			n, err := strconv.ParseUint(v, 10, 64)
			if err != nil {
				return c, fmt.Errorf("config: %s %q is not a whole number of satoshis", k, v)
			}
			switch k {
			case "fee_floor":
				c.Fee.Floor = &n
			case "fee_dust":
				c.Fee.Dust = &n
			default:
				c.Fee.MaxTx = n
			}
		case "fee_policy_urls":
			c.Fee.PolicyURLs = nil
			for _, u := range strings.Split(v, ",") {
				if u = strings.TrimSpace(u); u != "" {
					c.Fee.PolicyURLs = append(c.Fee.PolicyURLs, u)
				}
			}
		case "timeout":
			d, err := time.ParseDuration(v)
			if err != nil {
				return c, fmt.Errorf("config: timeout %q: %w", v, err)
			}
			c.Timeout = d
		case "quorum":
			var n int
			if _, err := fmt.Sscanf(v, "%d", &n); err != nil || n < 1 {
				return c, fmt.Errorf("config: quorum %q is not a positive integer", v)
			}
			c.Quorum = n
		default:
			return c, fmt.Errorf("%w: %q", ErrUnknownKey, k)
		}
	}
	return c, nil
}
