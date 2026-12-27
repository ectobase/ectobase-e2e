// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package guide

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// Shell is a bash that keeps its variables from one block to the next, as a person's
// terminal does.
type Shell struct {
	cmd    *exec.Cmd
	in     io.WriteCloser
	out    *bufio.Reader
	block  string // the file with the commands
	output string // the file with what they printed
	// Patience is how long Run repeats a block that only looks (Block.Repeats), every Pause.
	Patience, Pause time.Duration
}

// NewShell starts a bash in dir, with its files in tmp. It ends with ctx, and all that it
// started with it.
func NewShell(ctx context.Context, dir, tmp string) (*Shell, error) {
	s := &Shell{block: filepath.Join(tmp, "block.sh"), output: filepath.Join(tmp, "output"), Patience: 3 * time.Minute, Pause: 3 * time.Second}
	s.cmd = exec.CommandContext(ctx, "bash", "--noprofile", "--norc")
	s.cmd.Dir = dir
	s.cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	s.cmd.Cancel = func() error { return syscall.Kill(-s.cmd.Process.Pid, syscall.SIGTERM) }
	s.cmd.WaitDelay = 10 * time.Second
	s.cmd.Stderr = os.Stderr
	var err error
	if s.in, err = s.cmd.StdinPipe(); err != nil {
		return nil, err
	}
	out, err := s.cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	s.out = bufio.NewReader(out)
	return s, s.cmd.Start()
}

// Close ends the shell.
func (s *Shell) Close() error {
	_ = s.in.Close()
	return s.cmd.Wait()
}

// Run runs b and compares what it prints with the guide. A command that fails ends it, but
// for the ones that the guide shows failing. After an error of a block that is not one of
// those the shell is over.
func (s *Shell) Run(ctx context.Context, b Block) (string, error) {
	deadline := time.Now().Add(s.Patience)
	for {
		out, failed, err := s.once(b)
		if err != nil {
			return out, err
		}
		switch {
		case b.Fails() && failed == 0:
			err = fmt.Errorf("the guide shows an error, and there was none")
		case !b.Fails() && failed != 0:
			err = fmt.Errorf("exit status %d", failed)
		default:
			err = Match(b.Want, out)
		}
		if err == nil || !b.Repeats() || time.Now().After(deadline) {
			return out, err
		}
		select {
		case <-ctx.Done():
			return out, fmt.Errorf("%w; before that: %w", context.Cause(ctx), err)
		case <-time.After(s.Pause):
		}
	}
}

// once runs the commands of b, with nothing on their standard input. In the shell itself the
// first that fails ends the shell. A block that may fail runs in a subshell, and so sets no
// variable for the ones after it.
func (s *Shell) once(b Block) (out string, status int, err error) {
	if err := os.WriteFile(s.block, []byte(b.Code+"\n"), 0o600); err != nil {
		return "", 0, err
	}
	run := fmt.Sprintf(". '%s' </dev/null >'%s' 2>&1", s.block, s.output)
	if b.Fails() || b.Repeats() {
		run = fmt.Sprintf("set +e; ( set -e; %s ); echo $?; set -e\n", run)
	} else {
		run = fmt.Sprintf("set -e; %s; echo 0\n", run)
	}
	_, werr := io.WriteString(s.in, run)
	answer, rerr := s.out.ReadString('\n')
	text, err := os.ReadFile(s.output)
	if err != nil {
		return "", 0, err
	}
	if werr != nil || rerr != nil {
		return string(text), 0, fmt.Errorf("a command failed, and ended the shell")
	}
	status, err = strconv.Atoi(strings.TrimSpace(answer))
	return string(text), status, err
}
