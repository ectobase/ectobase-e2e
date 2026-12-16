// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

//go:build e2e

// Package e2e is ectobase's end-to-end suite. TestMain makes the
// environment (harness.Up), or reuses the one make e2e-up made
// (E2E_REUSE=1); TestE2E runs the scenarios in order; TestMain then
// removes the environment (harness.Down), unless E2E_KEEP=1. make e2e
// runs harness.Down once more afterwards, so that a go test timeout
// (which skips deferred code) leaves nothing behind.
package e2e

import (
	"context"
	"errors"
	"log"
	"os"
	"os/signal"
	"syscall"
	"testing"

	"github.com/ectobase/ectobase-e2e/internal/harness"
)

var (
	// env is the environment the scenarios run in.
	env *harness.Env
	// ctx ends on SIGINT or SIGTERM: the scenarios fail fast, and TestMain
	// still removes the environment.
	ctx context.Context
)

func TestMain(m *testing.M) { os.Exit(testMain(m)) }

func testMain(m *testing.M) int {
	var stop context.CancelFunc
	ctx, stop = signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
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
		if err != nil || !ok {
			log.Printf("E2E_REUSE=1 needs the environment make e2e-up made (%v)", err)
			return 1
		}
		env = e
	} else {
		env, err = harness.Up(ctx, repo)
		if err != nil {
			log.Print(err)
			if errors.Is(err, harness.ErrPreflight) {
				return 1
			}
			if derr := down(repo); derr != nil {
				log.Print(derr)
			}
			return 1
		}
	}
	code := m.Run()
	if !reuse {
		if err := down(repo); err != nil {
			log.Print(err)
			if code == 0 {
				code = 1
			}
		}
	}
	return code
}

// down removes the environment on a context of its own (an interrupt must
// not stop the cleanup), unless E2E_KEEP=1.
func down(repo string) error {
	if os.Getenv("E2E_KEEP") == "1" {
		log.Print("E2E_KEEP=1: the environment stays (make e2e-down removes it)")
		return nil
	}
	dctx, cancel := context.WithTimeout(context.Background(), harness.DownTimeout)
	defer cancel()
	return harness.Down(dctx, repo)
}
