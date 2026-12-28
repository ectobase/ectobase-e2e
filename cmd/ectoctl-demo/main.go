// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

// Command ectoctl-demo is an extension of ectoctl for the environment of make demo-up
// (https://e2e.ectobase.dev/try/): "ectoctl demo" starts it. It has what only this environment can do:
//
//	ectoctl demo break host|cell|central [NAME]   cut a host off its cell, or a cell off central, or stop central
//	ectoctl demo repair host|cell|central [NAME]  undo that
//
// Nothing here is part of ectobase.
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

	"github.com/ectobase/ectobase-e2e/internal/harness"
)

const usage = `usage:
  ectoctl demo break host NAME                  cut a host off its cell
  ectoctl demo break cell NAME                  cut a cell off central
  ectoctl demo break central                    stop central
  ectoctl demo repair host|cell|central [NAME]  undo that`

func main() {
	log.SetFlags(0)
	log.SetPrefix("ectoctl demo: ")
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	rc, err := run(ctx, os.Args[1:])
	stop()
	if err != nil {
		log.Print(err)
		rc = max(rc, 1)
	}
	os.Exit(rc)
}

// errUsage is a call that no command takes.
var errUsage = errors.New(usage)

func run(ctx context.Context, args []string) (int, error) {
	c, err := parse(args)
	if err != nil {
		return 2, err
	}
	e, err := environment()
	if err != nil {
		return 1, err
	}
	if c.verb == "break" {
		return 0, breakIt(ctx, e, c)
	}
	return 0, repair(ctx, e, c)
}

// call is a parsed command line. kind is what break and repair are for.
type call struct {
	verb, kind, name string
}

// parse reads the command line.
func parse(args []string) (call, error) {
	if len(args) < 2 || args[0] != "break" && args[0] != "repair" {
		return call{}, errUsage
	}
	c := call{verb: args[0], kind: args[1]}
	names := args[2:]
	switch {
	case c.kind == "central" && len(names) == 0:
		return c, nil
	case c.kind == "host" && len(names) == 1:
		if harness.CellOf(names[0]) == nil {
			return call{}, fmt.Errorf("there is no host %q; there are %v", names[0], harness.AllHosts())
		}
	case c.kind == "cell" && len(names) == 1:
		if harness.CellNamed(names[0]) == nil {
			return call{}, fmt.Errorf("there is no cell %q; there are %v", names[0], harness.Cells)
		}
	default:
		return call{}, errUsage
	}
	c.name = names[0]
	return c, nil
}

// environment is what make demo-up made in the repository of this program, bin/ectoctl-demo.
func environment() (*harness.Env, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	repo, err := harness.RepoRoot(filepath.Dir(exe))
	if err != nil {
		return nil, err
	}
	e, ok, err := harness.LoadEnv(repo)
	if err == nil && !ok {
		err = errors.New("there is no environment: make demo-up makes one")
	}
	return e, err
}

func breakIt(ctx context.Context, e *harness.Env, c call) error {
	switch c.kind {
	case "host":
		cell := harness.CellOf(c.name)
		if err := e.PartitionHost(ctx, c.name); err != nil {
			return err
		}
		fmt.Printf("%s no longer reaches the API of %s. Its VMs still run.\n", c.name, cell)
	case "cell":
		if err := e.PartitionCell(ctx, harness.CellNamed(c.name)); err != nil {
			return err
		}
		fmt.Printf("%s no longer reaches central. Its hosts and VMs still run.\n", c.name)
	default:
		if err := e.StopCentral(ctx); err != nil {
			return err
		}
		fmt.Println("central is stopped. The cells still run.")
	}
	return nil
}

func repair(ctx context.Context, e *harness.Env, c call) error {
	switch c.kind {
	case "host":
		if err := harness.HealHost(ctx, c.name); err != nil {
			return err
		}
		fmt.Printf("%s reaches the API of %s again.\n", c.name, harness.CellOf(c.name))
	case "cell":
		if err := e.HealCell(ctx, harness.CellNamed(c.name)); err != nil {
			return err
		}
		fmt.Printf("%s reaches central again.\n", c.name)
	default:
		if err := e.StartCentral(ctx); err != nil {
			return err
		}
		fmt.Println("central runs again.")
	}
	return nil
}
