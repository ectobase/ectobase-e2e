// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package harness

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestRunReturnsStdout(t *testing.T) {
	out, err := Run(t.Context(), "sh", "-c", "echo out; echo err >&2")
	if err != nil || out != "out\n" {
		t.Fatalf("Run = %q, %v; want %q, nil", out, err, "out\n")
	}
}

func TestRunFailureCarriesStderrAndStatus(t *testing.T) {
	out, err := Run(t.Context(), "sh", "-c", "echo partial; echo boom >&2; exit 3")
	if err == nil {
		t.Fatal("a failing command returned no error")
	}
	if out != "partial\n" {
		t.Errorf("stdout = %q, want %q", out, "partial\n")
	}
	if !strings.Contains(err.Error(), "boom") || !strings.Contains(err.Error(), "sh -c") {
		t.Errorf("error %q names neither the command nor its stderr", err)
	}
	if got := ExitCode(err); got != 3 {
		t.Errorf("ExitCode = %d, want 3", got)
	}
	if got := Stderr(err); got != "boom" {
		t.Errorf("Stderr = %q, want boom", got)
	}
}

func TestCmdDirStdinEnv(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	out, err := Cmd{
		Name:  "sh",
		Args:  []string{"-c", `pwd; cat; echo "$E2E_X"`},
		Dir:   dir,
		Stdin: strings.NewReader("in\n"),
		Env:   []string{"E2E_X=x"},
	}.Run(t.Context())
	if want := dir + "\nin\nx\n"; err != nil || out != want {
		t.Fatalf("Run = %q, %v; want %q", out, err, want)
	}
}

func TestExitCodeOfANonExitError(t *testing.T) {
	_, err := Run(t.Context(), "/nonexistent/e2e-binary")
	if err == nil || ExitCode(err) != -1 {
		t.Fatalf("Run of a missing binary = %v, ExitCode %d; want an error and -1", err, ExitCode(err))
	}
}

// A grandchild that ignores SIGINT and keeps the pipes open must not keep
// Run waiting after its context ends, nor outlive Run: Run kills the
// command's whole process group. The error says that the context ended.
func TestRunReturnsOnCancelDespiteAGrandchild(t *testing.T) {
	defer func(d time.Duration) { waitDelay = d }(waitDelay)
	waitDelay = 500 * time.Millisecond
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	start := time.Now()
	// sh ignores SIGINT (trap ""), so only waitDelay ends it; the
	// background sleep inherits the ignored SIGINT and the pipes.
	out, err := Run(ctx, "sh", "-c", `trap "" INT; sleep 30 & echo $!; wait`)
	if took := time.Since(start); took > 200*time.Millisecond+waitDelay+time.Second {
		t.Errorf("Run took %v after its context ended", took)
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("Run = %v; want an error carrying context.DeadlineExceeded", err)
	}
	pid, perr := strconv.Atoi(strings.TrimSpace(out))
	if perr != nil {
		t.Fatalf("the grandchild's pid: %q: %v", out, perr)
	}
	deadline := time.Now().Add(2 * time.Second)
	for !processGone(pid) && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if !processGone(pid) {
		_ = syscall.Kill(pid, syscall.SIGKILL)
		t.Errorf("the grandchild %d outlived Run", pid)
	}
}

// processGone reports whether pid is no process, or a zombie that its new
// parent has yet to reap.
func processGone(pid int) bool {
	b, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "stat"))
	if err != nil {
		return true
	}
	s := string(b)
	f := strings.Fields(s[strings.LastIndexByte(s, ')')+1:])
	return len(f) > 0 && f[0] == "Z"
}

// A command runs in a process group of its own (a terminal's second ^C
// does not reach it), and the end of its context interrupts the whole
// group with SIGINT, which a command can handle.
func TestRunInterruptsItsOwnProcessGroup(t *testing.T) {
	out, err := Run(t.Context(), "sh", "-c", `set -- $(cat /proc/$$/stat); echo $5`)
	if err != nil || strings.TrimSpace(out) == strconv.Itoa(syscall.Getpgrp()) {
		t.Errorf("the command's process group = %q, %v; want one of its own, not %d", out, err, syscall.Getpgrp())
	}
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	out, err = Run(ctx, "sh", "-c", `trap 'echo interrupted; exit 7' INT; sleep 5; echo not interrupted`)
	if out != "interrupted\n" || ExitCode(err) != 7 {
		t.Errorf("Run of a command that handles SIGINT = %q, %v; want it interrupted (status 7)", out, err)
	}
}
