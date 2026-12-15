// Package homelock is the lock on a home: the directory that holds the
// identity, the coin and the record of what was spent. Two processes that
// each hold those files in memory would each write them back whole, and one
// would put back coin the other spent, so one process at a time opens it.
//
// The lock is an exclusive flock on the file "lock" in the home. It is the
// kernel's, so it ends with the process and a crash never leaves it held.
// It excludes other processes on the same host only: a flock does not reach
// across hosts on a shared file tree.
package homelock

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"time"
)

// LockFile is the file in a home the flock is taken on.
const LockFile = "lock"

// ErrInUse is a home another process on this host holds.
var ErrInUse = errors.New("homelock: the home is in use by another process")

// poll paces the wait for a home another process holds.
const poll = 50 * time.Millisecond

// Options are how a home is locked. The zero value takes the lock without
// waiting.
type Options struct {
	// Wait is how long to wait for a home another process holds before
	// answering ErrInUse. Zero does not wait.
	Wait time.Duration
}

// Lock takes the home for this process. The returned function releases it
// and may be called more than once. A home another process holds is
// ErrInUse once Options.Wait has passed; when ctx ends first, the error is
// ctx's, not ErrInUse. A home that does not exist
// is the file system's error (fs.ErrNotExist): Lock creates the lock file,
// never the directory.
func Lock(ctx context.Context, home string, opt Options) (unlock func(), err error) {
	f, err := os.OpenFile(filepath.Join(home, LockFile), os.O_CREATE|os.O_RDWR, 0o600) //nolint:gosec // the home's own file
	if err != nil {
		return nil, err
	}
	deadline := time.Now().Add(opt.Wait)
	for {
		err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) //nolint:gosec // a file descriptor
		if err == nil {
			break
		}
		if errors.Is(err, syscall.EINTR) {
			continue
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) {
			_ = f.Close()
			return nil, err
		}
		held := fmt.Errorf("%w: %s", ErrInUse, home)
		if !time.Now().Before(deadline) {
			_ = f.Close()
			return nil, held
		}
		select {
		case <-ctx.Done():
			_ = f.Close()
			return nil, fmt.Errorf("homelock: waiting for the home %s, which another process holds: %w", home, ctx.Err())
		case <-time.After(poll):
		}
	}
	var once sync.Once
	return func() {
		once.Do(func() {
			_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN) //nolint:gosec // a file descriptor
			_ = f.Close()
		})
	}, nil
}
