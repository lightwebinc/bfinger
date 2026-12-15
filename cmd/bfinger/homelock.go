package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"

	"github.com/lightwebinc/bcommon/homelock"
)

// readOnlyCommands are the owner commands that only read the home, so they
// run beside a command that holds it: doctor (which takes the lock itself
// for -backed-up, the one thing it writes) and domain-docs (which reads
// the identity key and writes outside the home). Every other owner command
// spends from the home's coin or writes its state, and takes the lock.
var readOnlyCommands = map[string]bool{"doctor": true, "domain-docs": true}

// lockHome takes the home's lock: one command that spends from the coin or
// writes the state at a time, on one host. The lease names the host that
// uses the home; another host is refused until -take-lease, because a flock
// does not reach across hosts on a shared or synchronized tree. A home that
// does not exist has neither coin nor state, so there is nothing to take
// and the command itself says what is missing.
func (g *global) lockHome(ctx context.Context) (func(), error) {
	unlock, err := homelock.Lock(ctx, g.cfg.Home, homelock.Options{TakeLease: g.takeLease, Override: "-take-lease", HostID: g.cfg.HostID})
	switch {
	case errors.Is(err, homelock.ErrInUse):
		return nil, usage(fmt.Sprintf("another bfinger command is using the home %s (one at a time)", g.cfg.Home))
	case errors.Is(err, homelock.ErrLeased):
		return nil, usage(err.Error())
	case errors.Is(err, fs.ErrNotExist):
		return func() {}, nil
	case err != nil:
		return nil, fmt.Errorf("lock the home %s: %w", g.cfg.Home, err)
	}
	return unlock, nil
}

// lockFor takes the home's lock for an owner command before the command
// opens anything. The order matters: the coin is read into memory when the
// wallet is opened and written back whole when it changes, so a coin read
// before the lock is one another command may spend in between. A help
// request touches no home and takes nothing.
func (g *global) lockFor(ctx context.Context, cmd string, args []string) (func(), error) {
	if readOnlyCommands[cmd] || (len(args) > 0 && isHelp(args[0])) {
		return func() {}, nil
	}
	if cmd == "init" {
		// init is the command that makes the home, and two of them at
		// once must not each make an identity in it. It takes no
		// arguments, and says so before it makes anything: a mistyped
		// command line must not leave a directory behind.
		if len(args) != 0 {
			return nil, usage("init takes no arguments (bfinger init -h)")
		}
		if err := os.MkdirAll(g.cfg.Home, 0o700); err != nil {
			return nil, err
		}
	}
	return g.lockHome(ctx)
}
