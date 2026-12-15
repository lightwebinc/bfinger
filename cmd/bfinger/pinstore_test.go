package main

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/lightwebinc/bfinger/internal/config"
	"github.com/lightwebinc/bfinger/internal/reader/knownkeys"
	"github.com/lightwebinc/bfinger/internal/reader/verify"
)

const otherKey = "02c6047f9441ed7d6d3045406e95c07cd85c778e4b8cef3ca7abac09b95c709ee5"

// lookedUp is a lookup of acct that read the store as it is now and
// verified an answer under key: what applyPin is handed.
func lookedUp(t *testing.T, g *global, acct, key string, res verify.Result) *lookupResult {
	t.Helper()
	recs, err := knownkeys.Load(g.cfg.KnownKeys)
	if err != nil {
		t.Fatal(err)
	}
	res.Code = verify.Verified
	lr := &lookupResult{Acct: acct, Code: verify.Verified, Identity: key, Finger: "SHA256:test", Seq: 5, Mined: true}
	lr.res, lr.recs = &res, recs
	if r, ok := knownkeys.ActiveFor(recs, acct); ok {
		lr.pin, lr.pinOK = r, true
	} else {
		lr.pin = r
	}
	return lr
}

func pinStore(t *testing.T) *global {
	t.Helper()
	return &global{cfg: config.Config{KnownKeys: filepath.Join(t.TempDir(), "known_keys")}}
}

func apply(t *testing.T, g *global, lr *lookupResult) error {
	t.Helper()
	stdout, _ := tempFile(t)
	stderr, _ := tempFile(t)
	return applyPin(g, lr, &readerFlags{yes: true}, stdout, stderr)
}

func stateOf(t *testing.T, g *global, acct string) pinState {
	t.Helper()
	recs, err := knownkeys.Load(g.cfg.KnownKeys)
	if err != nil {
		t.Fatal(err)
	}
	return pinStateOf(recs, acct)
}

// TestPinsOfTwoLookupsBothSurvive: two lookups of different addresses each
// read the store before either wrote it. Each used to save the list it had
// read, so the second save dropped the first one's pin.
func TestPinsOfTwoLookupsBothSurvive(t *testing.T) {
	g := pinStore(t)
	alice := lookedUp(t, g, "alice@example.com", testKey, verify.Result{FirstContact: true})
	bob := lookedUp(t, g, "bob@example.com", otherKey, verify.Result{FirstContact: true})
	if err := apply(t, g, alice); err != nil {
		t.Fatal(err)
	}
	if err := apply(t, g, bob); err != nil {
		t.Fatal(err)
	}
	if a, b := stateOf(t, g, "alice@example.com"), stateOf(t, g, "bob@example.com"); a.key != testKey || b.key != otherKey {
		t.Errorf("after both lookups: alice %+v, bob %+v", a, b)
	}
	if alice.Pinned == "" || bob.Pinned == "" {
		t.Errorf("the lookups do not report their pins: %q, %q", alice.Pinned, bob.Pinned)
	}
}

// TestConcurrentPinWriters runs many writers of different addresses at
// once, through the lookup's path and through keys trust.
func TestConcurrentPinWriters(t *testing.T) {
	g := pinStore(t)
	const n = 24
	var wg sync.WaitGroup
	errs := make(chan error, n)
	for i := 0; i < n; i++ {
		acct := fmt.Sprintf("user%d@example.com", i)
		// Every writer has read the store before any of them writes.
		lr := lookedUp(t, g, acct, testKey, verify.Result{FirstContact: true})
		stdout, _ := tempFile(t)
		stderr, _ := tempFile(t)
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			if i%2 == 0 {
				errs <- applyPin(g, lr, &readerFlags{yes: true}, stdout, stderr)
				return
			}
			errs <- cmdKeys(context.Background(), g, []string{"trust", acct, "-key", otherKey}, stdout, stderr)
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Error(err)
		}
	}
	recs, err := knownkeys.Load(g.cfg.KnownKeys)
	if err != nil {
		t.Fatal(err)
	}
	if len(recs) != n {
		t.Errorf("%d pins after %d writers of different addresses", len(recs), n)
	}
	for i := 0; i < n; i++ {
		if !pinStateOf(recs, fmt.Sprintf("user%d@example.com", i)).pinned {
			t.Errorf("the pin of writer %d was lost", i)
		}
	}
}

// TestStalePinDoesNotUndoARetire: a lookup verified an answer against an
// active pin; before it writes, the address is retired. Saving what the
// lookup read would make the retired key active again.
func TestStalePinDoesNotUndoARetire(t *testing.T) {
	for name, res := range map[string]verify.Result{
		"a sequence advance": {},
		"a rotation":         {Rotated: true},
	} {
		t.Run(name, func(t *testing.T) {
			g := pinStore(t)
			if err := apply(t, g, lookedUp(t, g, "alice@example.com", testKey, verify.Result{FirstContact: true})); err != nil {
				t.Fatal(err)
			}
			key := testKey
			if res.Rotated {
				key = otherKey
			}
			stale := lookedUp(t, g, "alice@example.com", key, res)
			other := lookedUp(t, g, "bob@example.com", otherKey, verify.Result{FirstContact: true})

			if err := apply(t, g, lookedUp(t, g, "alice@example.com", testKey, verify.Result{Retired: true})); err != nil {
				t.Fatal(err)
			}
			if s := stateOf(t, g, "alice@example.com"); s.kind != knownkeys.Retired {
				t.Fatalf("not retired: %+v", s)
			}
			err := apply(t, g, stale)
			if err == nil || !strings.Contains(err.Error(), "changed while this lookup ran") {
				t.Errorf("the stale lookup's write: %v, want a refusal", err)
			}
			if s := stateOf(t, g, "alice@example.com"); s.kind != knownkeys.Retired || !s.pinned {
				t.Errorf("the retirement was undone: %+v", s)
			}
			// Another address's stale list does not undo it either.
			if err := apply(t, g, other); err != nil {
				t.Fatal(err)
			}
			if s := stateOf(t, g, "alice@example.com"); s.kind != knownkeys.Retired || !s.pinned {
				t.Errorf("another address's lookup undid the retirement: %+v", s)
			}
			if !stateOf(t, g, "bob@example.com").pinned {
				t.Error("the other address was not pinned")
			}
		})
	}
}

// TestStalePinAgainstOtherChanges is the rest of what can happen to an
// address's pin between a lookup's read and its write.
func TestStalePinAgainstOtherChanges(t *testing.T) {
	const acct = "alice@example.com"
	first := verify.Result{FirstContact: true}

	t.Run("first contact, pinned meanwhile to the same key", func(t *testing.T) {
		g := pinStore(t)
		stale := lookedUp(t, g, acct, testKey, first)
		if err := apply(t, g, lookedUp(t, g, acct, testKey, first)); err != nil {
			t.Fatal(err)
		}
		if err := apply(t, g, stale); err != nil {
			t.Errorf("two first contacts with one key: %v", err)
		}
	})
	t.Run("first contact, pinned meanwhile to another key", func(t *testing.T) {
		g := pinStore(t)
		stale := lookedUp(t, g, acct, testKey, first)
		if err := apply(t, g, lookedUp(t, g, acct, otherKey, first)); err != nil {
			t.Fatal(err)
		}
		if err := apply(t, g, stale); err == nil {
			t.Error("a first contact replaced a pin written meanwhile")
		}
		if s := stateOf(t, g, acct); s.key != otherKey {
			t.Errorf("pin %+v", s)
		}
	})
	t.Run("advance, forgotten meanwhile", func(t *testing.T) {
		g := pinStore(t)
		if err := apply(t, g, lookedUp(t, g, acct, testKey, first)); err != nil {
			t.Fatal(err)
		}
		stale := lookedUp(t, g, acct, testKey, verify.Result{})
		stdout, _ := tempFile(t)
		if err := cmdKeys(context.Background(), g, []string{"forget", acct}, stdout, stdout); err != nil {
			t.Fatal(err)
		}
		if err := apply(t, g, stale); err == nil {
			t.Error("a lookup pinned again what keys forget removed meanwhile")
		}
		if stateOf(t, g, acct).pinned {
			t.Error("the forgotten pin is back")
		}
	})
	t.Run("advance, advanced further meanwhile", func(t *testing.T) {
		g := pinStore(t)
		if err := apply(t, g, lookedUp(t, g, acct, testKey, first)); err != nil {
			t.Fatal(err)
		}
		stale := lookedUp(t, g, acct, testKey, verify.Result{})
		later := lookedUp(t, g, acct, testKey, verify.Result{})
		later.Seq = 9
		if err := apply(t, g, later); err != nil {
			t.Fatal(err)
		}
		if err := apply(t, g, stale); err != nil {
			t.Errorf("an older answer for the same key: %v", err)
		}
		recs, _ := knownkeys.Load(g.cfg.KnownKeys)
		if r, _ := knownkeys.ActiveFor(recs, acct); r.Seq != 9 {
			t.Errorf("sequence %d, want the later 9", r.Seq)
		}
	})
	t.Run("retire, retired meanwhile", func(t *testing.T) {
		g := pinStore(t)
		if err := apply(t, g, lookedUp(t, g, acct, testKey, first)); err != nil {
			t.Fatal(err)
		}
		stale := lookedUp(t, g, acct, testKey, verify.Result{Retired: true})
		if err := apply(t, g, lookedUp(t, g, acct, testKey, verify.Result{Retired: true})); err != nil {
			t.Fatal(err)
		}
		if err := apply(t, g, stale); err != nil {
			t.Errorf("two retirements: %v", err)
		}
		if s := stateOf(t, g, acct); s.kind != knownkeys.Retired {
			t.Errorf("pin %+v", s)
		}
	})
}

// TestKeysTrustChecksTheStoreAsItIs: trust without -force does not replace
// a pin that was written after the command would have read the store, and
// forget leaves the other addresses' pins.
func TestKeysTrustChecksTheStoreAsItIs(t *testing.T) {
	g := pinStore(t)
	stdout, _ := tempFile(t)
	keys := func(args ...string) error { return cmdKeys(context.Background(), g, args, stdout, stdout) }
	if err := keys("trust", "alice@example.com", "-key", testKey); err != nil {
		t.Fatal(err)
	}
	if err := keys("trust", "bob@example.com", "-key", otherKey); err != nil {
		t.Fatal(err)
	}
	if err := keys("trust", "alice@example.com", "-key", otherKey); err == nil {
		t.Error("trust replaced a pin without -force")
	}
	if err := keys("forget", "alice@example.com"); err != nil {
		t.Fatal(err)
	}
	if err := keys("forget", "alice@example.com"); err == nil {
		t.Error("forget of no pin succeeded")
	}
	if stateOf(t, g, "alice@example.com").pinned || stateOf(t, g, "bob@example.com").key != otherKey {
		t.Error("forget removed the wrong pin")
	}
}

// TestUpdateHoldsTheLockOnlyForTheWrite: the store's lock is free while no
// write is being made, and a change that fails saves nothing.
func TestUpdateHoldsTheLockOnlyForTheWrite(t *testing.T) {
	g := pinStore(t)
	done := make(chan error, 1)
	_, err := knownkeys.Update(g.cfg.KnownKeys, func(recs []knownkeys.Record) ([]knownkeys.Record, error) {
		// A second writer waits for this one rather than writing under it.
		go func() {
			_, err := knownkeys.Update(g.cfg.KnownKeys, func(recs []knownkeys.Record) ([]knownkeys.Record, error) {
				if len(recs) != 1 {
					return nil, fmt.Errorf("the second writer read %d pins, before the first saved", len(recs))
				}
				return knownkeys.Pin(recs, "bob@example.com", otherKey, 0, "SHA256:test", time.Now())
			})
			done <- err
		}()
		select {
		case err := <-done:
			return nil, fmt.Errorf("the second writer did not wait: %v", err)
		case <-time.After(150 * time.Millisecond):
		}
		return knownkeys.Pin(recs, "alice@example.com", testKey, 0, "SHA256:test", time.Now())
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if _, err := knownkeys.Update(g.cfg.KnownKeys, func([]knownkeys.Record) ([]knownkeys.Record, error) {
		return nil, fmt.Errorf("no")
	}); err == nil || err.Error() != "no" {
		t.Errorf("a failed change: %v", err)
	}
	recs, _ := knownkeys.Load(g.cfg.KnownKeys)
	if len(recs) != 2 {
		t.Errorf("%d pins, want 2", len(recs))
	}
}
