// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

// Command e2e-console runs one shell command on a machine's serial
// console, through the host's MachineRuntime Exec (ERI), and prints its
// output; it exits with the command's status, or with
//
//	254  the console failed before the command line was typed: running
//	     e2e-console again cannot run the command twice
//	255  the console failed after the command line may have reached the
//	     guest, or e2e-console was called wrongly: do not run it again
//	     blindly
//
// (a command's own 254 or 255 reads the same). A start that the runtime
// refuses because another session holds the console is retried within
// the timeout. After a timeout it interrupts the command (^C) and takes
// up to 2 s more to close the session. The suite copies it onto every
// host and runs it with docker exec:
//
//	e2e-console --id <instance UID> --machine-id <Machine UID> --epoch N [--timeout 1m] -- COMMAND
//
// With --interactive and no command it connects its own terminal, which has to be in raw
// mode, with the console until ctrl-] is typed (ectoctl demo console).
//
// The id, machine id and epoch are the MachineRef core's computelet uses: the
// central MachineInstance's UID, the Machine's UID and the epoch.
package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	machinev1alpha1 "github.com/ectobase/ectobase/eri/gen/ectobase/eri/machine/v1alpha1"
	"github.com/ectobase/ectobase/eri/socket"
)

// The statuses of a failure of the console itself, never of the command.
const (
	exitNotTyped = 254
	exitConsole  = 255
)

func main() { os.Exit(run(os.Args[1:])) }

func run(args []string) int {
	fs := flag.NewFlagSet("e2e-console", flag.ContinueOnError)
	endpoint := fs.String("endpoint", "unix:///run/ectobase/eri/machine.sock", "the MachineRuntime's ERI endpoint")
	id := fs.String("id", "", "the machine's id: the central MachineInstance's UID")
	machineID := fs.String("machine-id", "", "the Machine's UID")
	epoch := fs.Int64("epoch", 0, "the instance's epoch")
	timeout := fs.Duration("timeout", time.Minute, "how long it may take, the wait for the shell included")
	interact := fs.Bool("interactive", false, "connect the terminal with the console, until ctrl-]")
	fs.Usage = func() {
		_, _ = fmt.Fprintln(fs.Output(), "usage: e2e-console --id ID --machine-id UID --epoch N [--endpoint E] [--timeout D] -- COMMAND")
		_, _ = fmt.Fprintln(fs.Output(), "       e2e-console --id ID --machine-id UID --epoch N [--endpoint E] --interactive")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return exitConsole
	}
	command := strings.Join(fs.Args(), " ")
	if *id == "" || *machineID == "" || *epoch <= 0 || (command == "") != *interact {
		fs.Usage()
		return exitConsole
	}
	if *interact {
		return runInteractive(*endpoint, &machinev1alpha1.MachineRef{Id: *id, MachineId: *machineID, Epoch: *epoch})
	}
	if err := checkCommand(command); err != nil {
		fmt.Fprintf(os.Stderr, "e2e-console: %v\n", err)
		return exitConsole
	}
	ctx, cancel := context.WithTimeout(context.Background(), *timeout)
	defer cancel()
	conn, err := socket.Dial(*endpoint)
	if err != nil {
		fmt.Fprintf(os.Stderr, "e2e-console: %v\n", err)
		return exitNotTyped
	}
	defer func() { _ = conn.Close() }()
	ref := &machinev1alpha1.MachineRef{Id: *id, MachineId: *machineID, Epoch: *epoch}
	body, rc, err := session(ctx, machinev1alpha1.NewMachineRuntimeClient(conn), ref, command, newNonce(), 2*time.Second)
	if err != nil {
		fmt.Fprintf(os.Stderr, "e2e-console: %v\n", err)
		if typed(err) {
			return exitConsole
		}
		return exitNotTyped
	}
	fmt.Print(body)
	return rc
}

func runInteractive(endpoint string, ref *machinev1alpha1.MachineRef) int {
	conn, err := socket.Dial(endpoint)
	if err == nil {
		defer func() { _ = conn.Close() }()
		err = interactive(context.Background(), machinev1alpha1.NewMachineRuntimeClient(conn), ref, os.Stdin, os.Stdout)
	}
	if err == nil {
		return 0
	}
	if busy(err) {
		err = errors.New("another session has this console; try again once it has ended")
	}
	fmt.Fprintf(os.Stderr, "\r\ne2e-console: %v\r\n", err)
	return exitConsole
}

// newNonce is 12 random hex digits: each run's markers are its own, even
// with an earlier run's output still in the console's buffer.
func newNonce() string {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
