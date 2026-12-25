// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

//go:build e2e

// Package e2e is ectobase's end-to-end suite. TestMain makes the
// environment (harness.Up), or reuses the one make e2e-up made
// (E2E_REUSE=1); TestE2E runs the scenarios in order; TestMain then
// removes the environment (harness.Down), unless E2E_KEEP=1.
//
// Up and the scenarios share one deadline, E2E_TIMEOUT after the start:
// when it passes, the scenarios fail fast and TestMain still removes the
// environment. make e2e gives go test a -timeout that leaves room for
// that (harness.GoTestTimeout). If the scenarios have not returned
// harness.WatchdogGrace after the deadline, a watchdog dumps the
// goroutines, runs Down and exits. make e2e runs Down once more
// afterwards, for what no code in this process can catch: a SIGKILL, or
// a panic on a goroutine of a scenario's own.
package e2e

import (
	"context"
	"errors"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"runtime/pprof"
	"syscall"
	"testing"
	"time"

	"github.com/ectobase/ectobase-e2e/internal/harness"
)

var (
	// env is the environment the scenarios run in.
	env *harness.Env
	// ctx ends on SIGINT or SIGTERM, and at the run's deadline: the
	// scenarios fail fast, and TestMain still removes the environment.
	ctx context.Context
)

func TestMain(m *testing.M) { os.Exit(testMain(m)) }

func testMain(m *testing.M) int {
	sigCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	timeout, err := harness.RunTimeout()
	if err != nil {
		log.Print(err)
		return 1
	}
	deadline := time.Now().Add(timeout)
	var cancel context.CancelFunc
	ctx, cancel = context.WithDeadline(sigCtx, deadline)
	defer cancel()
	repo, err := harness.RepoRoot(".")
	if err != nil {
		log.Print(err)
		return 1
	}
	lock, err := harness.AcquireLock()
	if err != nil {
		log.Print(err)
		return 1
	}
	defer lock.Release()
	reuse := os.Getenv("E2E_REUSE") == "1"
	if reuse {
		e, ok, err := harness.LoadEnv(repo)
		switch {
		case err != nil:
			log.Printf("E2E_REUSE=1: reading the environment make e2e-up made: %v", err)
			return 1
		case !ok:
			log.Print("E2E_REUSE=1 needs the environment make e2e-up made; there is none")
			return 1
		}
		env = e
		if err := errors.Join(env.CheckLiveMigration(), env.CheckDelegation()); err != nil {
			log.Printf("E2E_REUSE=1: %v", err)
			return 1
		}
	} else {
		env, err = harness.Up(ctx, repo)
		if err != nil {
			log.Print(err)
			if errors.Is(err, harness.ErrPreflight) {
				return 1
			}
			ended(sigCtx, timeout)
			if env != nil {
				collectLogs()
			}
			if derr := down(repo); derr != nil {
				log.Print(derr)
			}
			return 1
		}
	}
	w := harness.StartWatchdog(time.Until(deadline)+harness.WatchdogGrace, func() {
		log.Printf("the scenarios did not return within %v of E2E_TIMEOUT (%v); the goroutines:", harness.WatchdogGrace, timeout)
		_ = pprof.Lookup("goroutine").WriteTo(os.Stderr, 2)
		if !reuse {
			if err := down(repo); err != nil {
				log.Print(err)
			}
		}
		os.Exit(1)
	})
	code := m.Run()
	w.Finish() // when the watchdog fired, it exits and this never returns
	if code != 0 {
		collectLogs()
	}
	if !reuse {
		ended(sigCtx, timeout)
		if err := down(repo); err != nil {
			log.Print(err)
			if code == 0 {
				code = 1
			}
		}
	}
	return code
}

// ended says why the run stopped early, if it did: an interrupt, or the
// deadline.
func ended(sigCtx context.Context, timeout time.Duration) {
	switch {
	case sigCtx.Err() != nil:
		log.Print("interrupted; cleaning up (Down runs to its end; further interrupts are ignored)")
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		log.Printf("E2E_TIMEOUT (%v) passed; cleaning up", timeout)
	}
}

// down removes the environment on a context of its own (an interrupt or
// the deadline must not stop the cleanup), unless E2E_KEEP=1.
func down(repo string) error {
	if os.Getenv("E2E_KEEP") == "1" {
		log.Print("E2E_KEEP=1: the environment stays (make e2e-down removes it)")
		return nil
	}
	dctx, cancel := context.WithTimeout(context.Background(), harness.DownTimeout)
	defer cancel()
	return harness.Down(dctx, repo)
}

// collectLogs writes the failure's logs into artifacts/<UTC time>/, on a
// context of its own: the deadline may have passed.
func collectLogs() {
	dir := filepath.Join(env.Repo, "artifacts", time.Now().UTC().Format("20060102T150405Z"))
	cctx, cancel := context.WithTimeout(context.Background(), harness.LogsTimeout)
	defer cancel()
	if err := harness.CollectLogs(cctx, env, dir); err != nil {
		log.Printf("collecting the logs: %v", err)
		return
	}
	log.Printf("the failure's logs are in %s", dir)
}
