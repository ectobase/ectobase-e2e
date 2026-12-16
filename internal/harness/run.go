// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package harness

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"
)

// waitDelay bounds how long Run waits for a command after its context
// ended (or after it exited) for its output pipes: a grandchild that
// keeps them open must not keep Run waiting.
var waitDelay = 10 * time.Second

// Verbose makes Run log every command it runs (E2E_VERBOSE=1).
var Verbose = os.Getenv("E2E_VERBOSE") == "1"

// Cmd is a command to run.
type Cmd struct {
	Name string
	// Args appear in errors and in E2E_VERBOSE's log: a secret never goes
	// in them, but on Stdin or in a file.
	Args []string
	// Dir is the working directory; "" is the current one.
	Dir string
	// Stdin is the standard input; nil is none.
	Stdin io.Reader
	// Env is added to the process's environment.
	Env []string
	// ShowStderr also copies standard error, as it comes, to the harness's
	// own when E2E_VERBOSE=1 (nix's build log).
	ShowStderr bool
}

func (c Cmd) String() string { return strings.Join(append([]string{c.Name}, c.Args...), " ") }

// Run runs c and returns its standard output, also when it fails; the
// error of a failure names the command and carries its standard error.
func (c Cmd) Run(ctx context.Context) (string, error) {
	cmd := exec.CommandContext(ctx, c.Name, c.Args...)
	cmd.Dir = c.Dir
	cmd.Stdin = c.Stdin
	// A process group of its own: a terminal's ^C goes to the harness
	// only, which then ends its commands through their contexts, while
	// Down's commands run on. Pdeathsig kills the command when the harness
	// dies (strictly: when the OS thread that started it ends; the Go
	// runtime ends a thread only when a goroutine locked to it with
	// runtime.LockOSThread exits, which the harness never does).
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Pdeathsig: syscall.SIGKILL}
	// The end of the context interrupts the whole group (SIGINT, as a ^C
	// would); waitDelay later, the command is killed and its pipes closed.
	// After a cancel, once the command is done, Run kills what is left of
	// its group (members that ignore SIGINT). Without a cancel it does not:
	// a background member of a command that succeeded may outlive Run.
	cmd.Cancel = func() error {
		err := syscall.Kill(-cmd.Process.Pid, syscall.SIGINT)
		if errors.Is(err, syscall.ESRCH) {
			return os.ErrProcessDone
		}
		return err
	}
	cmd.WaitDelay = waitDelay
	if len(c.Env) > 0 {
		cmd.Env = append(os.Environ(), c.Env...)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if Verbose && c.ShowStderr {
		cmd.Stderr = io.MultiWriter(&stderr, os.Stderr)
	}
	if Verbose {
		log.Printf("+ %s", c)
	}
	err := cmd.Run()
	if ctx.Err() != nil && cmd.Process != nil {
		killGroup(cmd.Process.Pid)
	}
	if err != nil {
		if ctx.Err() != nil {
			err = fmt.Errorf("%w (%w)", err, ctx.Err())
		}
		return stdout.String(), &CmdError{Cmd: c.String(), Err: err, Stderr: strings.TrimSpace(stderr.String())}
	}
	return stdout.String(), nil
}

// killGroup kills the process group pgid with SIGKILL; a group that is
// already gone (ESRCH) is fine. While a member lives, the group's id
// cannot be reused: Linux hands out no pid that is still a group's id.
// A negligible risk remains once every member has exited: the pids wrap
// around to pgid and that new process makes a group of its own (setsid
// or setpgid) before the kill, which then hits an unrelated group.
func killGroup(pgid int) {
	if err := syscall.Kill(-pgid, syscall.SIGKILL); err != nil && !errors.Is(err, syscall.ESRCH) {
		log.Printf("killing the process group %d: %v", pgid, err)
	}
}

// Run runs name with args (see Cmd.Run).
func Run(ctx context.Context, name string, args ...string) (string, error) {
	return Cmd{Name: name, Args: args}.Run(ctx)
}

// CmdError is a command that failed.
type CmdError struct {
	Cmd    string
	Err    error
	Stderr string
}

func (e *CmdError) Error() string {
	if e.Stderr == "" {
		return fmt.Sprintf("%s: %v", e.Cmd, e.Err)
	}
	return fmt.Sprintf("%s: %v: %s", e.Cmd, e.Err, e.Stderr)
}

func (e *CmdError) Unwrap() error { return e.Err }

// ExitCode is the exit status of the command err comes from, or -1 when
// it did not exit (it did not start, or a signal killed it).
func ExitCode(err error) int {
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return ee.ExitCode()
	}
	return -1
}

// Stderr is the standard error of the command err comes from, or "".
func Stderr(err error) string {
	var ce *CmdError
	if errors.As(err, &ce) {
		return ce.Stderr
	}
	return ""
}
