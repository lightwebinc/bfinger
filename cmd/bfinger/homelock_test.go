package main

import (
	"bufio"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lightwebinc/bfinger/internal/homelock"
)

// bf runs one command against a home, with a config file of its own so the
// user's is never read.
func bf(t *testing.T, home string, args ...string) (code int, out, errOut string) {
	t.Helper()
	cfg := filepath.Join(t.TempDir(), "config")
	if err := os.WriteFile(cfg, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	stdout, readOut := tempFile(t)
	stderr, readErr := tempFile(t)
	code = run(append([]string{"-config", cfg, "-home", home}, args...), stdout, stderr)
	return code, readOut(), readErr()
}

// holdHome holds a home's lock in another process until release is called:
// this test binary run again, which takes the lock and waits on its stdin.
func holdHome(t *testing.T, home string) (release func()) {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run", "^TestHomeLockHolder$")
	cmd.Env = append(os.Environ(), "BFINGER_TEST_HOLD_HOME="+home)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := false
	release = func() {
		if !done {
			done = true
			_ = stdin.Close()
			_ = cmd.Wait()
		}
	}
	t.Cleanup(release)
	if line, _ := bufio.NewReader(stdout).ReadString('\n'); line != "held\n" {
		t.Fatalf("the holder answered %q", line)
	}
	return release
}

// TestHomeLockHolder is the other process of holdHome; alone it does nothing.
func TestHomeLockHolder(t *testing.T) {
	home := os.Getenv("BFINGER_TEST_HOLD_HOME")
	if home == "" {
		return
	}
	unlock, err := homelock.Lock(context.Background(), home, homelock.Options{})
	if err != nil {
		_, _ = os.Stdout.WriteString("failed " + err.Error() + "\n")
		return
	}
	_, _ = os.Stdout.WriteString("held\n")
	_, _ = os.Stdin.Read(make([]byte, 1)) // until the parent closes it
	unlock()
}

// TestHomeIsLockedOneCommandAtATime: while another process holds the home,
// every command that spends or writes is refused before it opens anything,
// and the commands that only read still answer.
func TestHomeIsLockedOneCommandAtATime(t *testing.T) {
	home := filepath.Join(t.TempDir(), "home")
	if code, _, errOut := bf(t, home, "init"); code != 0 {
		t.Fatalf("init: exit %d: %s", code, errOut)
	}
	if fi, err := os.Stat(filepath.Join(home, homelock.LockFile)); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("init left no lock file at 0600: %v %v", fi, err)
	}
	identity, err := os.ReadFile(filepath.Join(home, "identity.json"))
	if err != nil {
		t.Fatal(err)
	}

	release := holdHome(t, home)
	for _, args := range [][]string{
		{"init"},
		{"fund", "-txid", strings.Repeat("11", 32)},
		{"create", "alice@example.com", "-yes"},
		{"status", "away", "-yes"},
		{"rotate", "-yes"},
		{"retire", "-yes"},
		{"kill", "-yes"},
		{"pay", "bob@example.com", "1000", "-yes"},
		{"receive", "payment.json"},
		{"publish"},
		{"link", "add", "bob@example.com", "-yes"},
		{"grant", "notes", "bob@example.com"},
		{"deliver", "release.bfr"},
		{"open", "delivery.bfd"},
		{"inbox"},
		{"serve-wallet"},
		{"doctor", "-backed-up"},
	} {
		code, _, errOut := bf(t, home, args...)
		if code != 2 || !strings.Contains(errOut, "another bfinger command is using the home "+home) {
			t.Errorf("bfinger %s while the home is held: exit %d: %s", strings.Join(args, " "), code, errOut)
		}
	}
	// Every owner command is either refused above or named read-only.
	tried := map[string]bool{"init": true, "fund": true, "create": true, "status": true, "rotate": true, "retire": true, "kill": true,
		"pay": true, "receive": true, "publish": true, "link": true, "grant": true, "deliver": true, "open": true, "inbox": true, "serve-wallet": true}
	for name := range ownerCommands {
		if !tried[name] && !readOnlyCommands[name] {
			t.Errorf("owner command %q is neither tried against a held home nor read-only", name)
		}
	}
	for name := range readOnlyCommands {
		if _, ok := ownerCommands[name]; !ok {
			t.Errorf("read-only command %q is no owner command", name)
		}
	}

	// Reading goes on beside the holder: doctor, domain-docs, and help.
	if code, out, errOut := bf(t, home, "doctor"); strings.Contains(errOut, "is using the home") || !strings.Contains(out, "identity ") {
		t.Errorf("doctor while the home is held: exit %d: %s%s", code, out, errOut)
	}
	site := filepath.Join(t.TempDir(), "site")
	if code, _, errOut := bf(t, home, "domain-docs", "alice@example.com", "-host", "https://finger.example.com", "-out", site); code != 0 {
		t.Errorf("domain-docs while the home is held: exit %d: %s", code, errOut)
	}
	if code, out, errOut := bf(t, home, "create", "-h"); code != 0 || strings.Contains(errOut, "is using the home") {
		t.Errorf("create -h while the home is held: exit %d: %s%s", code, out, errOut)
	}
	if after, err := os.ReadFile(filepath.Join(home, "identity.json")); err != nil || string(after) != string(identity) {
		t.Errorf("the identity changed while the home was held: %v", err)
	}

	// The holder ends, and its lock with it.
	release()
	if code, _, errOut := bf(t, home, "init"); code != 0 || strings.Contains(errOut, "is using the home") {
		t.Errorf("init after the holder ended: exit %d: %s", code, errOut)
	}
	if code, out, errOut := bf(t, home, "doctor", "-backed-up"); strings.Contains(errOut, "is using the home") {
		t.Errorf("doctor -backed-up after the holder ended: exit %d: %s%s", code, out, errOut)
	}
}

// TestLockDoesNotMakeAHome: a command against a home that is not there is
// answered as before, and leaves no directory behind; init is what makes one.
func TestLockDoesNotMakeAHome(t *testing.T) {
	home := filepath.Join(t.TempDir(), "absent")
	// init with anything after it is refused before the home is made.
	for _, args := range [][]string{{"init", "now"}, {"init", "-yes"}} {
		if code, _, errOut := bf(t, home, args...); code != 2 || !strings.Contains(errOut, "init takes no arguments") {
			t.Errorf("bfinger %s: exit %d: %s", strings.Join(args, " "), code, errOut)
		}
		if _, err := os.Stat(home); err == nil {
			t.Fatalf("bfinger %s made the home", strings.Join(args, " "))
		}
	}
	if code, out, _ := bf(t, home, "init", "-h"); code != 0 || !strings.Contains(out, "usage: bfinger init") {
		t.Errorf("init -h: exit %d: %s", code, out)
	}
	if _, err := os.Stat(home); err == nil {
		t.Fatal("init -h made the home")
	}
	if code, _, errOut := bf(t, home, "inbox"); code == 0 || strings.Contains(errOut, "lock") {
		t.Errorf("inbox with no home: exit %d: %s", code, errOut)
	}
	if _, err := os.Stat(home); err == nil {
		t.Errorf("a command that is not init made the home")
	}
}
