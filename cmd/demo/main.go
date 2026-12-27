// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

// Command demo is what is clumsy with kubectl alone in the environment of make demo-up
// (https://e2e.ectobase.dev/try/):
//
//	demo console NAME                     the serial console of a VM, until ctrl-]
//	demo console NAME [--epoch N] -- CMD  one command on it, with its output and exit status
//	demo move NAME --to CELL [--live]     move a VM, within its cell or to another one
//	demo break host|cell|central [NAME]   cut a host off its cell, or a cell off central, or stop central
//	demo repair host|cell|central [NAME]  undo that
//
// It prints the kubectl commands that it uses to change something. Nothing here is part of
// ectobase.
package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/ectobase/ectobase-e2e/internal/harness"
)

const usage = `usage:
  demo console NAME                     the serial console of a VM, until ctrl-]
  demo console NAME [--epoch N] -- CMD  one command on it
  demo move NAME --to CELL [--live]     move a VM, within its cell or to another one
  demo break host NAME                  cut a host off its cell
  demo break cell NAME                  cut a cell off central
  demo break central                    stop central
  demo repair host|cell|central [NAME]  undo that`

func main() {
	log.SetFlags(0)
	log.SetPrefix("demo: ")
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
	switch c.verb {
	case "console":
		return console(ctx, e, c)
	case "move":
		return 0, move(ctx, e, c)
	case "break":
		return 0, breakIt(ctx, e, c)
	default:
		return 0, repair(ctx, e, c)
	}
}

// call is a parsed command line. kind is what break and repair are for.
type call struct {
	verb, kind, name string
	command          string // console
	epoch            int64  // console
	to               *harness.Cell
	live             bool
}

// parse reads the command line. Flags may stand before and after the name.
func parse(args []string) (call, error) {
	if len(args) == 0 {
		return call{}, errUsage
	}
	c := call{verb: args[0]}
	args = args[1:]
	if i := slices.Index(args, "--"); i >= 0 {
		c.command = strings.Join(args[i+1:], " ")
		if c.verb != "console" || c.command == "" {
			return call{}, errUsage
		}
		args = args[:i]
	}
	var names []string
	for i := 0; i < len(args); i++ {
		flag, value, inline := strings.Cut(args[i], "=")
		next := func() (string, error) {
			if inline {
				return value, nil
			}
			if i++; i == len(args) {
				return "", fmt.Errorf("%s needs a value", flag)
			}
			return args[i], nil
		}
		switch {
		case !strings.HasPrefix(flag, "-"):
			names = append(names, args[i])
		case c.verb == "console" && flag == "--epoch":
			v, err := next()
			if err == nil {
				c.epoch, err = strconv.ParseInt(v, 10, 64)
			}
			if err != nil || c.epoch <= 0 {
				return call{}, fmt.Errorf("--epoch needs a number above 0")
			}
		case c.verb == "move" && flag == "--to":
			v, err := next()
			if err != nil {
				return call{}, err
			}
			if c.to = harness.CellNamed(v); c.to == nil {
				return call{}, fmt.Errorf("there is no cell %q; there are %v", v, harness.Cells)
			}
		case c.verb == "move" && args[i] == "--live":
			c.live = true
		default:
			return call{}, errUsage
		}
	}
	switch c.verb {
	case "console", "move":
		if len(names) != 1 || c.verb == "move" && c.to == nil {
			return call{}, errUsage
		}
		c.name = names[0]
		return c, nil
	case "break", "repair":
		if len(names) == 0 {
			return call{}, errUsage
		}
		c.kind = names[0]
		switch {
		case c.kind == "central" && len(names) == 1:
			return c, nil
		case c.kind == "host" && len(names) == 2:
			if harness.CellOf(names[1]) == nil {
				return call{}, fmt.Errorf("there is no host %q; there are %v", names[1], harness.AllHosts())
			}
		case c.kind == "cell" && len(names) == 2:
			if harness.CellNamed(names[1]) == nil {
				return call{}, fmt.Errorf("there is no cell %q; there are %v", names[1], harness.Cells)
			}
		default:
			return call{}, errUsage
		}
		c.name = names[1]
		return c, nil
	}
	return call{}, errUsage
}

// environment is what make demo-up made in the repository of this program, bin/demo.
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

// consoleTimeout bounds one command on a console, the wait for the guest's shell included.
const consoleTimeout = 2 * time.Minute

func console(ctx context.Context, e *harness.Env, c call) (int, error) {
	g, err := e.FindRun(ctx, harness.TenantNamespace, c.name, c.epoch)
	if err != nil {
		return 1, err
	}
	if c.command != "" {
		out, rc, err := e.Console(ctx, g, c.command, consoleTimeout)
		fmt.Print(out)
		return rc, err
	}
	fmt.Printf("%s runs on %s (%s, epoch %d). ctrl-] ends the session.\n", c.name, g.Node, g.Cell, g.Epoch)
	// docker's terminal is raw already, and the container's gets raw by stty: every key goes
	// to the guest.
	cmd := exec.CommandContext(ctx, "docker", "exec", "-it", g.Node, "sh", "-c", `stty raw -echo && exec "$@"`, "sh",
		harness.ConsolePath, "--endpoint", harness.MachineEndpoint, "--id", g.ID, "--machine-id", g.MachineID,
		"--epoch", strconv.FormatInt(g.Epoch, 10), "--interactive")
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	err = cmd.Run()
	fmt.Println()
	return 0, err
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
