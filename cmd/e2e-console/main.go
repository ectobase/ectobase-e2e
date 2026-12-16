// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

// Command e2e-console runs one shell command on a machine's serial
// console, through the host's MachineRuntime Exec (ERI), and prints its
// output; it exits with the command's status, or 255 when the console
// itself fails. The suite copies it onto every host and runs it with
// docker exec:
//
//	e2e-console --id <instance UID> --machine-id <Machine UID> --epoch N [--timeout 1m] -- COMMAND
//
// The id, machine id and epoch are the MachineRef core's poollet uses: the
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

// consoleError is the status of a failure of the console itself, never of
// the command.
const consoleError = 255

func main() { os.Exit(run(os.Args[1:])) }

func run(args []string) int {
	fs := flag.NewFlagSet("e2e-console", flag.ContinueOnError)
	endpoint := fs.String("endpoint", "unix:///run/ectobase/eri/machine.sock", "the MachineRuntime's ERI endpoint")
	id := fs.String("id", "", "the machine's id: the central MachineInstance's UID")
	machineID := fs.String("machine-id", "", "the Machine's UID")
	epoch := fs.Int64("epoch", 0, "the instance's epoch")
	timeout := fs.Duration("timeout", time.Minute, "how long it may take, the wait for the shell included")
	fs.Usage = func() {
		_, _ = fmt.Fprintln(fs.Output(), "usage: e2e-console --id ID --machine-id UID --epoch N [--endpoint E] [--timeout D] -- COMMAND")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return consoleError
	}
	command := strings.Join(fs.Args(), " ")
	if *id == "" || *machineID == "" || *epoch <= 0 || command == "" {
		fs.Usage()
		return consoleError
	}
	if err := checkCommand(command); err != nil {
		fmt.Fprintf(os.Stderr, "e2e-console: %v\n", err)
		return consoleError
	}
	ctx, cancel := context.WithTimeout(context.Background(), *timeout)
	defer cancel()
	conn, err := socket.Dial(*endpoint)
	if err != nil {
		fmt.Fprintf(os.Stderr, "e2e-console: %v\n", err)
		return consoleError
	}
	defer func() { _ = conn.Close() }()
	ref := &machinev1alpha1.MachineRef{Id: *id, MachineId: *machineID, Epoch: *epoch}
	body, rc, err := session(ctx, machinev1alpha1.NewMachineRuntimeClient(conn), ref, command, newNonce(), 2*time.Second)
	if err != nil {
		fmt.Fprintf(os.Stderr, "e2e-console: %v\n", err)
		return consoleError
	}
	fmt.Print(body)
	return rc
}

// newNonce is 12 random hex digits: each run's markers are its own, even
// with an earlier run's output still in the console's buffer.
func newNonce() string {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
