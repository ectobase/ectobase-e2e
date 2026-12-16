// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"sync"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/ectobase/ectobase/eri/eristatus"
	machinev1alpha1 "github.com/ectobase/ectobase/eri/gen/ectobase/eri/machine/v1alpha1"
)

// The markers framing a command on the console. The guest's shell prints
// them; the tty's echo of the typed line never holds one, because the
// line splits each with quotes (echo "E2E""B<nonce>").
//   E2ER<nonce>              the shell reads input (the ready probe)
//   E2EB<nonce>              the command starts
//   E2EE<nonce> rc=<status>  the command ended with status

func readyLine(nonce string) string { return `echo "E2E""R` + nonce + `"` }

// commandLine runs the command in a subshell whose standard input is
// /dev/null: it never reads what is typed after it (a ^C, a next run's
// lines).
func commandLine(command, nonce string) string {
	return `echo "E2E""B` + nonce + `"; ( ` + command + ` ) </dev/null; echo "E2E""E` + nonce + ` rc=$?"`
}

// maxLine caps a typed line well under busybox's line editor, which keeps
// at most 1024 bytes of a line (CONFIG_FEATURE_EDITING_MAX_LEN) and drops
// the rest: a longer command would run cut short, or not end its marker.
const maxLine = 900

// checkCommand refuses a command that the console cannot take as one
// typed line: one whose line (with a 12-digit nonce, newNonce's) is longer
// than maxLine, or one with a control byte (below 0x20, or DEL): a newline
// or carriage return would end the line early, a tab completes, ^C, ^D,
// ^U and DEL edit it. It does not parse the shell: a '#' comments out the
// rest of the line, the end marker included, and unbalanced quotes or
// parentheses leave the shell waiting for more (PS2). Either way the end
// marker never comes and the run times out; the next run's ^C clears it.
func checkCommand(command string) error {
	for i := 0; i < len(command); i++ {
		if b := command[i]; b < 0x20 || b == 0x7f {
			return fmt.Errorf("the command holds the control byte %#02x at offset %d; a console line takes none", b, i)
		}
	}
	if n := len(commandLine(command, strings.Repeat("0", 12))); n > maxLine {
		return fmt.Errorf("the command's console line is %d bytes; at most %d fit (busybox's line editor)", n, maxLine)
	}
	return nil
}

// normalize turns the tty's line endings into "\n".
func normalize(s string) string {
	return strings.ReplaceAll(strings.ReplaceAll(s, "\r\n", "\n"), "\r", "")
}

// isReady reports whether the console's output shows the ready marker.
func isReady(out, nonce string) bool {
	return strings.Contains(normalize(out), "E2ER"+nonce+"\n")
}

// result extracts the command's output and status once its end marker,
// with a complete status line, is in the console's output. Lines that
// start with "E2E-" are the guest init's (E2E-DHCP renew …, written to the
// console at any time), not the command's, and are left out.
func result(out, nonce string) (body string, rc int, done bool) {
	s := normalize(out)
	begin := "E2EB" + nonce + "\n"
	b := strings.Index(s, begin)
	if b < 0 {
		return "", 0, false
	}
	rest := s[b+len(begin):]
	end := "E2EE" + nonce + " rc="
	e := strings.Index(rest, end)
	if e < 0 {
		return "", 0, false
	}
	tail := rest[e+len(end):]
	nl := strings.Index(tail, "\n")
	if nl < 0 {
		return "", 0, false
	}
	rc, err := strconv.Atoi(strings.TrimSpace(tail[:nl]))
	if err != nil {
		return "", 0, false
	}
	var kept strings.Builder
	for _, l := range strings.SplitAfter(rest[:e], "\n") {
		if !strings.HasPrefix(l, "E2E-") {
			kept.WriteString(l)
		}
	}
	return kept.String(), rc, true
}

// lastLines is the last n lines of s.
func lastLines(s string, n int) string {
	lines := strings.Split(strings.TrimRight(normalize(s), "\n"), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}

// sessionError is a failure of the console, never of the command.
type sessionError struct {
	// typed: the command line may have reached the guest. When it did
	// not, running the command again cannot run it twice.
	typed bool
	err   error
}

func (e *sessionError) Error() string { return e.err.Error() }
func (e *sessionError) Unwrap() error { return e.err }

// typed reports whether session's err came after the command line may
// have reached the guest.
func typed(err error) bool {
	var se *sessionError
	return errors.As(err, &se) && se.typed
}

// busy reports whether err is cloud-hypervisor's refusal of a second
// console session of a machine (pkg/runtime/exec.go): FailedPrecondition
// without an ERI reason (a stale epoch or a fence carries one) and the
// message "machine … already has a console session". A session's server
// side ends a moment after its client has gone.
func busy(err error) bool {
	st, ok := status.FromError(err)
	return ok && st.Code() == codes.FailedPrecondition && eristatus.Reason(err) == "" &&
		strings.Contains(st.Message(), "already has a console session")
}

const (
	// busyRetry is the pause between starts that a busy console refused.
	busyRetry = 100 * time.Millisecond
	// slack is how long the stream outlives the session's deadline: the
	// time to interrupt a command that timed out and to close the session.
	slack = 2 * time.Second
)

// session runs command on the machine's console (see attempt). It starts
// the session again, every busyRetry until ctx ends, while the console is
// busy with another session; nothing is typed before a start succeeds.
func session(ctx context.Context, c machinev1alpha1.MachineRuntimeClient, ref *machinev1alpha1.MachineRef, command, nonce string, resend time.Duration) (string, int, error) {
	for {
		body, rc, err := attempt(ctx, c, ref, command, nonce, resend)
		if err == nil || typed(err) || !busy(err) {
			return body, rc, err
		}
		select {
		case <-ctx.Done():
			return "", 0, &sessionError{err: fmt.Errorf("%w: the console stayed busy: %w", ctx.Err(), err)}
		case <-time.After(busyRetry):
		}
	}
}

// attempt opens the machine's console (Exec, epoch-checked by the
// runtime), types ^C (it ends what a previous session left in the
// foreground and clears a half-typed line or a PS2 continuation; jobs in
// the background go on), types the ready probe every resend until the
// shell answers it (a guest still booting drops input), then types the
// command once, and returns its output and status. It then closes its
// side and waits for the server to end the stream: the server has then
// released the console, and a next session is not refused. When ctx ends
// after the command was typed, it types ^C before it closes. The stream
// outlives ctx by slack for that.
func attempt(ctx context.Context, c machinev1alpha1.MachineRuntimeClient, ref *machinev1alpha1.MachineRef, command, nonce string, resend time.Duration) (string, int, error) {
	sctx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	defer cancel()
	defer context.AfterFunc(ctx, func() { time.AfterFunc(slack, cancel) })()
	stream, err := c.Exec(sctx)
	if err != nil {
		return "", 0, &sessionError{err: err}
	}
	var (
		mu  sync.Mutex
		out strings.Builder
	)
	recvErr := make(chan error, 1)
	go func() {
		for {
			resp, err := stream.Recv()
			if err != nil {
				recvErr <- err
				return
			}
			mu.Lock()
			out.Write(resp.GetStdout())
			mu.Unlock()
		}
	}()
	output := func() string {
		mu.Lock()
		defer mu.Unlock()
		return out.String()
	}
	// ended is set once the server ended the stream; endErr is its status
	// (nil for OK).
	var (
		ended  bool
		endErr error
	)
	setEnd := func(err error) {
		ended = true
		if !errors.Is(err, io.EOF) {
			endErr = err
		}
	}
	// waitEnd waits up to d for the server to end the stream.
	waitEnd := func(d time.Duration) bool {
		if !ended {
			t := time.NewTimer(d)
			defer t.Stop()
			select {
			case err := <-recvErr:
				setEnd(err)
			case <-t.C:
			}
		}
		return ended
	}
	sent := false
	fail := func(err error) (string, int, error) { return "", 0, &sessionError{typed: sent, err: err} }
	// timedOut ends a session whose deadline passed. An end marker that
	// came before the session saw it is no timeout: the command ran, and
	// its result stands (nothing is interrupted).
	timedOut := func() (string, int, error) {
		if body, rc, done := result(output(), nonce); sent && done {
			_ = stream.CloseSend()
			waitEnd(slack)
			return body, rc, nil
		}
		if sent {
			_ = stream.Send(&machinev1alpha1.ExecRequest{Input: &machinev1alpha1.ExecRequest_Stdin{Stdin: []byte{0x03}}})
		}
		_ = stream.CloseSend()
		waitEnd(slack)
		return fail(fmt.Errorf("%w; the console's last output:\n%s", ctx.Err(), lastLines(output(), 20)))
	}
	closed := func() (string, int, error) {
		if body, rc, done := result(output(), nonce); sent && done {
			return body, rc, nil
		}
		err := endErr
		if err == nil {
			err = errors.New("the server ended the session")
		}
		return fail(fmt.Errorf("the console closed: %w; its last output:\n%s", err, lastLines(output(), 20)))
	}
	// A failed Send says only io.EOF: the stream's status, or the timeout,
	// is what ended it.
	sendFailed := func(err error) (string, int, error) {
		if ctx.Err() != nil {
			return timedOut()
		}
		if waitEnd(slack) {
			return closed()
		}
		return fail(err)
	}
	send := func(b string) error {
		return stream.Send(&machinev1alpha1.ExecRequest{Input: &machinev1alpha1.ExecRequest_Stdin{Stdin: []byte(b)}})
	}
	start := &machinev1alpha1.ExecRequest{Input: &machinev1alpha1.ExecRequest_Start{Start: &machinev1alpha1.ExecStart{Ref: ref}}}
	if err := stream.Send(start); err != nil {
		return sendFailed(err)
	}
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	var lastReady time.Time
	cleared := false
	for {
		select {
		case <-ctx.Done():
			return timedOut()
		case err := <-recvErr:
			setEnd(err)
			return closed()
		case <-tick.C:
		}
		if ctx.Err() != nil {
			return timedOut()
		}
		o := output()
		if sent {
			if body, rc, done := result(o, nonce); done {
				_ = stream.CloseSend()
				waitEnd(slack)
				return body, rc, nil
			}
			continue
		}
		if !cleared {
			if err := send("\x03"); err != nil {
				return sendFailed(err)
			}
			cleared = true
			continue
		}
		if isReady(o, nonce) {
			sent = true
			if err := send(commandLine(command, nonce) + "\n"); err != nil {
				return sendFailed(err)
			}
			continue
		}
		if time.Since(lastReady) >= resend {
			if err := send(readyLine(nonce) + "\n"); err != nil {
				return sendFailed(err)
			}
			lastReady = time.Now()
		}
	}
}
