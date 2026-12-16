// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package harness

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

// Lock is the host-wide lock of one run: one environment per host.
type Lock struct{ f *os.File }

// LockPath is the lock file: ${XDG_RUNTIME_DIR:-$TMPDIR}/ectobase-e2e.lock.
func LockPath() string {
	dir := os.Getenv("XDG_RUNTIME_DIR")
	if dir == "" {
		dir = os.TempDir()
	}
	return filepath.Join(dir, "ectobase-e2e.lock")
}

// AcquireLock takes the lock, or fails at once when another process (or
// another open of the file) holds it.
func AcquireLock() (*Lock, error) {
	p := LockPath()
	f, err := os.OpenFile(p, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, fmt.Errorf("another ectobase-e2e run holds %s", p)
		}
		return nil, fmt.Errorf("locking %s: %w", p, err)
	}
	return &Lock{f: f}, nil
}

// Release lets the lock go.
func (l *Lock) Release() {
	_ = syscall.Flock(int(l.f.Fd()), syscall.LOCK_UN)
	_ = l.f.Close()
}
