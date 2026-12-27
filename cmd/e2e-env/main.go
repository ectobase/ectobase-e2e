// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

// Command e2e-env makes and removes the end-to-end environment by hand:
//
//	e2e-env preflight   check the host: tools, devices, Docker, disk, stale state
//	e2e-env up          make the environment and leave it running
//	e2e-env contexts    add its contexts to the kubeconfig that kubectl uses (make demo-up)
//	e2e-env down        remove it, and these contexts, and check that the host is clean
//	e2e-env logs        collect the environment's logs into artifacts/<time>/
//	e2e-env go-timeout  print go test's -timeout for E2E_TIMEOUT (make e2e)
//
// make e2e does the same around the scenarios. E2E_KEEP_ON_FAILURE=1
// keeps what a failed up made, for a look; make e2e-down removes it.
package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/ectobase/ectobase-e2e/internal/harness"
	"github.com/ectobase/ectobase-e2e/internal/kubeconfig"
)

func main() { os.Exit(run()) }

func run() int {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: e2e-env preflight|up|contexts|down|logs|go-timeout")
		return 2
	}
	if os.Args[1] == "go-timeout" {
		// No lock: make e2e asks before go test, whose TestMain takes it.
		d, err := harness.RunTimeout()
		if err != nil {
			log.Print(err)
			return 1
		}
		fmt.Println(harness.GoTestTimeout(d))
		return 0
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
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
	switch os.Args[1] {
	case "preflight":
		err = harness.Preflight(ctx, repo)
	case "up":
		if _, err = harness.Up(ctx, repo); err != nil && !errors.Is(err, harness.ErrPreflight) && os.Getenv("E2E_KEEP_ON_FAILURE") != "1" {
			log.Print(err)
			if ctx.Err() != nil {
				log.Print("interrupted; cleaning up (Down runs to its end; further interrupts are ignored)")
			}
			log.Print("removing what up made (E2E_KEEP_ON_FAILURE=1 keeps it)")
			if derr := down(repo); derr != nil {
				log.Print(derr)
			}
			log.Print("up: failed")
			return 1
		}
	case "down":
		err = down(repo)
	case "logs":
		e, ok, lerr := harness.LoadEnv(repo)
		if lerr != nil || !ok {
			err = fmt.Errorf("no environment to collect logs from (%v)", lerr)
			break
		}
		dir := filepath.Join(repo, "artifacts", time.Now().UTC().Format("20060102T150405Z"))
		if err = harness.CollectLogs(ctx, e, dir); err == nil {
			log.Printf("logs in %s", dir)
		}
	case "contexts":
		err = contexts(repo)
	default:
		fmt.Fprintln(os.Stderr, "usage: e2e-env preflight|up|contexts|down|logs|go-timeout")
		return 2
	}
	if err != nil {
		log.Print(err)
		return 1
	}
	log.Printf("%s: ok", os.Args[1])
	return 0
}

// down runs Down on a context of its own: an interrupt must not stop the
// cleanup. Its commands run in process groups of their own (harness.Run),
// so a terminal's ^C does not reach them either.
func down(repo string) error {
	ctx, cancel := context.WithTimeout(context.Background(), harness.DownTimeout)
	defer cancel()
	// Before Down, which removes the record of what was added.
	return errors.Join(harness.RemoveContexts(repo), harness.Down(ctx, repo))
}

func contexts(repo string) error {
	e, ok, err := harness.LoadEnv(repo)
	if err != nil || !ok {
		return fmt.Errorf("there is no environment (%v)", err)
	}
	files, err := kubeconfig.Files()
	if err != nil {
		return err
	}
	file, err := e.AddContexts(files)
	if err != nil {
		return err
	}
	log.Printf("kubectl and ectoctl use the context %s now, in %s", harness.DemoContext, file)
	return nil
}
