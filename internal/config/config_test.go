package config

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/lightwebinc/bcommon/mint"
)

func TestPrecedence(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config")
	file := "# deployment\nhost = http://192.0.2.10:8080\nheader_url = http://192.0.2.10:9178\ntimeout = 3s\nquorum = 2\n"
	if err := os.WriteFile(path, []byte(file), 0o600); err != nil {
		t.Fatal(err)
	}
	env := map[string]string{"BFINGER_TIMEOUT": "7s"}
	c, err := Load(path, func(k string) string { return env[k] })
	if err != nil {
		t.Fatal(err)
	}
	if c.Host != "http://192.0.2.10:8080" || c.HeaderURL != "http://192.0.2.10:9178" || c.Quorum != 2 {
		t.Fatalf("%+v", c)
	}
	if c.Timeout != 7*time.Second {
		t.Fatal("environment must override the file")
	}
	c, err = c.Apply(map[string]string{"timeout": "1s", "host": "http://192.0.2.11:8080"})
	if err != nil || c.Timeout != time.Second || c.Host != "http://192.0.2.11:8080" {
		t.Fatal("flags must override the environment")
	}
	// The three deployment addresses have no default.
	d := Defaults()
	if d.Host != "" || d.HeaderURL != "" || d.Facade != "" {
		t.Fatal("a deployment address acquired a default")
	}
}

func TestRefusals(t *testing.T) {
	if _, err := Parse(strings.NewReader("hots = x\n")); !errors.Is(err, ErrUnknownKey) {
		t.Fatalf("misspelt key: %v", err)
	}
	if _, err := Parse(strings.NewReader("host\n")); err == nil {
		t.Fatal("bare word accepted")
	}
	if _, err := Defaults().Apply(map[string]string{"quorum": "0"}); err == nil {
		t.Fatal("quorum 0 accepted")
	}
	if _, err := Defaults().Apply(map[string]string{"timeout": "soon"}); err == nil {
		t.Fatal("bad duration accepted")
	}
	if _, err := Defaults().Apply(map[string]string{"network": "mainnet"}); err == nil {
		t.Fatal("network mainnet accepted (the value is main)")
	}
	if c, err := Defaults().Apply(map[string]string{"network": "regtest"}); err != nil || c.Network != "regtest" {
		t.Fatalf("network regtest: %v %q", err, c.Network)
	}
	if Defaults().Network != "main" {
		t.Fatal("the default network is not main")
	}
	// A missing file is the default configuration, not an error.
	if _, err := Load(filepath.Join(t.TempDir(), "none"), func(string) string { return "" }); err != nil {
		t.Fatal(err)
	}
}

func TestHomeMovesKnownKeys(t *testing.T) {
	c, err := Defaults().Apply(map[string]string{"home": "/tmp/x"})
	if err != nil || c.KnownKeys != "/tmp/x/known_keys" {
		t.Fatalf("%v %+v", err, c)
	}
	c, err = Defaults().Apply(map[string]string{"home": "/tmp/x", "known_keys": "/elsewhere"})
	if err != nil || c.KnownKeys != "/elsewhere" {
		t.Fatalf("explicit known_keys must win: %v %+v", err, c)
	}
}

// The fee keys build a policy over the network's rate; nothing set is the
// default, and every value is checked as it is read.
func TestFeeKeys(t *testing.T) {
	c := Defaults()
	f, err := c.Fee.Fees(mint.DefaultFees)
	if err != nil || f != mint.DefaultFees || c.FundUnmined != "accept" {
		t.Fatalf("defaults: %v %+v %q", err, f, c.FundUnmined)
	}
	c, err = Defaults().Apply(map[string]string{"fee_rate": "50/1000", "fee_floor": "1", "fee_dust": "1", "fee_max_rate": "1/1",
		"fee_max_tx": "10000", "fee_source": "arc", "fee_policy_urls": "https://a.example, https://b.example", "fund_unmined": "refuse", "chain": "woc:test"})
	if err != nil {
		t.Fatal(err)
	}
	if f, err = c.Fee.Fees(mint.DefaultFees); err != nil || f.Rate != (mint.Rate{Sats: 50, Bytes: 1000}) || f.Floor != 1 || f.Dust != 1 || f.Max != 10000 {
		t.Fatalf("fees: %v %+v", err, f)
	}
	if len(c.Fee.PolicyURLs) != 2 || c.Fee.PolicyURLs[1] != "https://b.example" || c.FundUnmined != "refuse" || c.Chain != "woc:test" {
		t.Fatalf("%+v", c)
	}
	for k, v := range map[string]string{"fee_rate": "0/1000", "fee_max_rate": "x", "fee_source": "oracle", "fee_floor": "-1", "fund_unmined": "maybe", "private_hosts": "yes"} {
		if _, err := Defaults().Apply(map[string]string{k: v}); err == nil {
			t.Errorf("%s = %s accepted", k, v)
		}
	}
	if Defaults().PrivateHosts {
		t.Error("private_hosts is on by default")
	}
	if c, err := Defaults().Apply(map[string]string{"private_hosts": "true"}); err != nil || !c.PrivateHosts {
		t.Errorf("private_hosts = true: %+v, %v", c.PrivateHosts, err)
	}
}

// TestHeaderURLDefault: an unset header_url resolves to WhatsOnChain on the
// network, regtest has none, and an explicit one wins on any network.
func TestHeaderURLDefault(t *testing.T) {
	for _, tc := range []struct{ network, explicit, want string }{
		{"main", "", "woc:main"},
		{"test", "", "woc:test"},
		{"regtest", "", ""},
		{"main", "chaintracks:https://headers.example", "chaintracks:https://headers.example"},
		{"test", "woc:main", "woc:main"},
		{"regtest", "https://bridge.example", "https://bridge.example"},
	} {
		vals := map[string]string{"network": tc.network}
		if tc.explicit != "" {
			vals["header_url"] = tc.explicit
		}
		c, err := Defaults().Apply(vals)
		if err != nil {
			t.Fatal(err)
		}
		if got := c.Resolve().HeaderURL; got != tc.want {
			t.Errorf("network %s explicit %q: header_url %q, want %q", tc.network, tc.explicit, got, tc.want)
		}
	}
	if Defaults().HeaderURL != "" {
		t.Error("Defaults sets header_url before the network is known")
	}
}

// TestHostIDInHomeConfigRefused: host_id from a config file inside the home
// is refused, naming BFINGER_HOST_ID and -host-id; from a file outside the
// home, or from the environment, it is taken.
func TestHostIDInHomeConfigRefused(t *testing.T) {
	home := t.TempDir()
	in := filepath.Join(home, "config")
	out := filepath.Join(t.TempDir(), "config")
	for _, p := range []string{in, out} {
		if err := os.WriteFile(p, []byte("home = "+home+"\nhost_id = instance-a\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	noEnv := func(string) string { return "" }
	c, err := Load(in, noEnv)
	if err != nil {
		t.Fatal(err)
	}
	err = c.CheckHostID()
	if !errors.Is(err, ErrHostIDInHome) || !strings.Contains(err.Error(), "BFINGER_HOST_ID") || !strings.Contains(err.Error(), "-host-id") {
		t.Fatalf("host_id in the home's config: %v", err)
	}
	// The environment or a flag over the home's file is the value used,
	// so it is taken.
	envB := func(k string) string {
		if k == "BFINGER_HOST_ID" {
			return "instance-b"
		}
		return ""
	}
	if c, err := Load(in, envB); err != nil || c.HostID != "instance-b" || c.CheckHostID() != nil {
		t.Fatalf("BFINGER_HOST_ID over the home's config: %+v %v %v", c.HostID, err, c.CheckHostID())
	}
	if c, err := c.Apply(map[string]string{"host_id": "instance-c"}); err != nil || c.HostID != "instance-c" || c.CheckHostID() != nil {
		t.Fatalf("-host-id over the home's config: %+v %v %v", c.HostID, err, c.CheckHostID())
	}
	// Another key from a flag leaves the file's host_id refused.
	if c, err := c.Apply(map[string]string{"timeout": "5s"}); err != nil || !errors.Is(c.CheckHostID(), ErrHostIDInHome) {
		t.Fatalf("a flag that is not host_id: %v %v", err, c.CheckHostID())
	}
	if c, err = Load(out, noEnv); err != nil || c.HostID != "instance-a" || c.CheckHostID() != nil {
		t.Fatalf("host_id in a config outside the home: %+v %v %v", c.HostID, err, c.CheckHostID())
	}
	env := func(k string) string {
		if k == "BFINGER_HOST_ID" {
			return "instance-b"
		}
		return ""
	}
	if err := os.WriteFile(in, []byte("home = "+home+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if c, err = Load(in, env); err != nil || c.HostID != "instance-b" || c.CheckHostID() != nil {
		t.Fatalf("host_id from the environment beside the home's config: %+v %v %v", c.HostID, err, c.CheckHostID())
	}
}

// wallet_url takes the wallet wire and a desktop wallet's JSON interface,
// both loopback only.
func TestWalletURL(t *testing.T) {
	for _, u := range []string{"http://127.0.0.1:3301", "json+http://127.0.0.1:3321", "http://localhost:3301", "json+http://[::1]:3321"} {
		if c, err := Defaults().Apply(map[string]string{"wallet_url": u}); err != nil || c.WalletURL != u {
			t.Fatalf("%s: %v", u, err)
		}
	}
	for _, u := range []string{"http://192.0.2.10:3301", "json+http://192.0.2.10:3321", "ftp://127.0.0.1:3301", "auth+https://127.0.0.1:3301", "auth+https://wallet.example.com:3301", "json+http://user@127.0.0.1:3321", "http://user:pass@127.0.0.1:3301", "json+json+http://127.0.0.1:3321"} {
		if _, err := Defaults().Apply(map[string]string{"wallet_url": u}); err == nil {
			t.Fatalf("%s accepted", u)
		}
	}
}
