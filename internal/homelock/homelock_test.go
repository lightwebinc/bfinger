package homelock

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSecondHandleRefused(t *testing.T) {
	home := t.TempDir()
	unlock, err := Lock(context.Background(), home, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Lock(context.Background(), home, Options{}); !errors.Is(err, ErrInUse) || !strings.Contains(err.Error(), home) {
		t.Fatalf("second Lock: %v, want ErrInUse naming the home", err)
	}
	if fi, err := os.Stat(filepath.Join(home, LockFile)); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("lock file: %v %v, want mode 600", fi, err)
	}
	unlock()
	unlock() // a second release is nothing
	again, err := Lock(context.Background(), home, Options{})
	if err != nil {
		t.Fatalf("Lock after the release: %v", err)
	}
	again()
}

func TestWait(t *testing.T) {
	home := t.TempDir()
	unlock, err := Lock(context.Background(), home, Options{})
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	if _, err := Lock(context.Background(), home, Options{Wait: 120 * time.Millisecond}); !errors.Is(err, ErrInUse) {
		t.Fatalf("Lock past its wait: %v, want ErrInUse", err)
	}
	if d := time.Since(start); d < 120*time.Millisecond {
		t.Errorf("gave up after %s, before its wait", d)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Lock(ctx, home, Options{Wait: time.Minute}); !errors.Is(err, context.Canceled) || errors.Is(err, ErrInUse) {
		t.Fatalf("Lock with an ended context: %v, want context.Canceled", err)
	}
	go func() {
		time.Sleep(100 * time.Millisecond)
		unlock()
	}()
	second, err := Lock(context.Background(), home, Options{Wait: 10 * time.Second})
	if err != nil {
		t.Fatalf("Lock waiting for a release: %v", err)
	}
	second()
}

func TestMissingHome(t *testing.T) {
	home := filepath.Join(t.TempDir(), "absent")
	if _, err := Lock(context.Background(), home, Options{}); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("Lock on no directory: %v, want fs.ErrNotExist", err)
	}
	if _, err := os.Stat(home); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("Lock created the home: %v", err)
	}
}
