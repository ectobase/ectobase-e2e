// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	machinev1alpha1 "github.com/ectobase/ectobase/eri/gen/ectobase/eri/machine/v1alpha1"
)

// The markers framing a command on the console. The guest's shell prints
// them; the tty's echo of the typed line never holds one, because the
// line splits each with quotes (echo "E2E""B<nonce>").
//   E2ER<nonce>              the shell reads input (the ready probe)
//   E2EB<nonce>              the command starts
//   E2EE<nonce> rc=<status>  the command ended with status

func readyLine(nonce string) string { return `echo "E2E""R` + nonce + `"` }

func commandLine(command, nonce string) string {
	return `echo "E2E""B` + nonce + `"; ( ` + command + ` ); echo "E2E""E` + nonce + ` rc=$?"`
}

// maxLine caps a typed line well under busybox's line editor, which keeps
// at most 1024 bytes of a line (CONFIG_FEATURE_EDITING_MAX_LEN) and drops
// the rest: a longer command would run cut short, or not end its marker.
const maxLine = 900

// checkCommand refuses a command whose typed line (with a 12-digit nonce,
// newNonce's) would be longer than maxLine.
func checkCommand(command string) error {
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
// with a complete status line, is in the console's output.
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
	return rest[:e], rc, true
}

// lastLines is the last n lines of s.
func lastLines(s string, n int) string {
	lines := strings.Split(strings.TrimRight(normalize(s), "\n"), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}

// session opens the machine's console (Exec, epoch-checked by the
// runtime), types the ready probe every resend until the shell answers it
// (a guest still booting drops input), then types the command once, and
// returns its output and status.
func session(ctx context.Context, c machinev1alpha1.MachineRuntimeClient, ref *machinev1alpha1.MachineRef, command, nonce string, resend time.Duration) (string, int, error) {
	stream, err := c.Exec(ctx)
	if err != nil {
		return "", 0, err
	}
	start := &machinev1alpha1.ExecRequest{Input: &machinev1alpha1.ExecRequest_Start{Start: &machinev1alpha1.ExecStart{Ref: ref}}}
	if err := stream.Send(start); err != nil {
		return "", 0, err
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
	send := func(line string) error {
		return stream.Send(&machinev1alpha1.ExecRequest{Input: &machinev1alpha1.ExecRequest_Stdin{Stdin: []byte(line + "\n")}})
	}
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	var lastReady time.Time
	sent := false
	for {
		select {
		case <-ctx.Done():
			return "", 0, fmt.Errorf("%w; the console's last output:\n%s", ctx.Err(), lastLines(output(), 20))
		case err := <-recvErr:
			if body, rc, done := result(output(), nonce); sent && done {
				return body, rc, nil
			}
			return "", 0, fmt.Errorf("the console closed: %w; its last output:\n%s", err, lastLines(output(), 20))
		case <-tick.C:
		}
		o := output()
		if sent {
			if body, rc, done := result(o, nonce); done {
				_ = stream.CloseSend()
				return body, rc, nil
			}
			continue
		}
		if isReady(o, nonce) {
			if err := send(commandLine(command, nonce)); err != nil {
				return "", 0, err
			}
			sent = true
			continue
		}
		if time.Since(lastReady) >= resend {
			if err := send(readyLine(nonce)); err != nil {
				return "", 0, err
			}
			lastReady = time.Now()
		}
	}
}
