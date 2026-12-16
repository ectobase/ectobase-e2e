// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package harness

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestLockIsExclusive(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_RUNTIME_DIR", dir)
	if got, want := LockPath(), filepath.Join(dir, "ectobase-e2e.lock"); got != want {
		t.Fatalf("LockPath() = %q, want %q", got, want)
	}
	first, err := AcquireLock()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := AcquireLock(); err == nil || !strings.Contains(err.Error(), "another ectobase-e2e run") {
		t.Fatalf("a second AcquireLock = %v; want refused", err)
	}
	first.Release()
	third, err := AcquireLock()
	if err != nil {
		t.Fatalf("AcquireLock after Release = %v", err)
	}
	third.Release()
}

// The fallback is /tmp itself, not os.TempDir(): nix develop sets TMPDIR
// per shell, and two runs must find one lock.
func TestLockPathFallsBackToTmp(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", "")
	t.Setenv("TMPDIR", t.TempDir())
	if got := LockPath(); got != "/tmp/ectobase-e2e.lock" {
		t.Fatalf("LockPath() without XDG_RUNTIME_DIR = %q, want /tmp/ectobase-e2e.lock", got)
	}
}
