// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"errors"
	"io"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	"github.com/ectobase/ectobase/eri/eristatus"
	machinev1alpha1 "github.com/ectobase/ectobase/eri/gen/ectobase/eri/machine/v1alpha1"
	"github.com/ectobase/ectobase/eri/socket"
)

var (
	readyRE   = regexp.MustCompile(`^echo "E2E""R(\w+)"$`)
	commandRE = regexp.MustCompile(`^echo "E2E""B(\w+)"; \( (.*) \) </dev/null; echo "E2E""E\w+ rc=\$\?"$`)
)

// fakeShell is a MachineRuntime whose Console is a guest's serial console
// with a shell: it echoes each typed line (as a tty does) and answers the
// suite's markers.
type fakeShell struct {
	machinev1alpha1.UnimplementedMachineRuntimeServer
	want *machinev1alpha1.MachineRef

	mu sync.Mutex
	// ignoreReady ready lines are dropped, as a guest still booting drops
	// input.
	ignoreReady int
	// takenEarly: another session takes over when the shell answers.
	takenEarly bool
	// stuck: the shell waits for the rest of a line (PS2) until a ^C.
	stuck bool
	// starts and ends count the sessions begun and the handler's returns.
	starts, ends int
	// interrupts lists, per ^C, the command it interrupted ("" at the
	// prompt).
	interrupts []string
	running    string
	// afterEnd, when set, is called a moment (20 ms, well inside a
	// 100 ms tick of the client) after the command "late" printed its end
	// marker: the client's deadline passes right after the result came.
	afterEnd func()
}

func (f *fakeShell) counts() (starts, ends int, interrupts []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.starts, f.ends, slices.Clone(f.interrupts)
}

func (f *fakeShell) Console(stream grpc.BidiStreamingServer[machinev1alpha1.ConsoleRequest, machinev1alpha1.ConsoleResponse]) error {
	f.mu.Lock()
	f.starts++
	f.mu.Unlock()
	defer func() {
		f.mu.Lock()
		f.ends++
		f.mu.Unlock()
	}()
	first, err := stream.Recv()
	if err != nil {
		return err
	}
	if !proto.Equal(first.GetStart().GetRef(), f.want) {
		return eristatus.StaleEpoch("wrong ref")
	}
	send := func(s string) error { return stream.Send(&machinev1alpha1.ConsoleResponse{Stdout: []byte(s)}) }
	buf := ""
	for {
		msg, err := stream.Recv()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		for _, b := range msg.GetStdin() {
			if b != 0x03 {
				buf += string(b)
				continue
			}
			f.mu.Lock()
			f.interrupts = append(f.interrupts, f.running)
			f.running, f.stuck, buf = "", false, ""
			f.mu.Unlock()
			if err := send("^C\r\n/ # "); err != nil {
				return err
			}
		}
		for {
			line, rest, ok := strings.Cut(buf, "\n")
			if !ok {
				break
			}
			buf = rest
			if err := send(line + "\r\n"); err != nil {
				return err
			}
			if err := f.line(line, send); err != nil {
				return err
			}
		}
	}
}

// line runs a typed line.
func (f *fakeShell) line(line string, send func(string) error) error {
	f.mu.Lock()
	if f.stuck || f.running != "" {
		f.mu.Unlock()
		return nil
	}
	if m := readyRE.FindStringSubmatch(line); m != nil {
		if f.ignoreReady > 0 {
			f.ignoreReady--
			f.mu.Unlock()
			return nil
		}
		f.mu.Unlock()
		if f.takenEarly {
			return eristatus.ConsoleTakenOver("another session")
		}
		return send("E2ER" + m[1] + "\r\n")
	}
	m := commandRE.FindStringSubmatch(line)
	if m == nil {
		f.mu.Unlock()
		return nil
	}
	switch m[2] {
	case "hang":
		f.running = "hang"
		f.mu.Unlock()
		return send("E2EB" + m[1] + "\r\n")
	case "poweroff":
		f.mu.Unlock()
		_ = send("E2EB" + m[1] + "\r\n")
		return status.Error(codes.NotFound, "the machine was deleted")
	case "taken over":
		f.mu.Unlock()
		_ = send("E2EB" + m[1] + "\r\nhalf of it\r\n")
		return eristatus.ConsoleTakenOver("another session")
	case "late":
		after := f.afterEnd
		f.mu.Unlock()
		err := send("E2EB" + m[1] + "\r\nlate\r\nE2EE" + m[1] + " rc=0\r\n/ # ")
		if after != nil {
			time.AfterFunc(20*time.Millisecond, after)
		}
		return err
	}
	f.mu.Unlock()
	out, rc := fakeRun(m[2])
	return send("E2EB" + m[1] + "\r\n" + out + "E2EE" + m[1] + " rc=" + strconv.Itoa(rc) + "\r\n/ # ")
}

func fakeRun(cmd string) (string, int) {
	switch cmd {
	case "echo hello":
		return "hello\r\n", 0
	case "printf x; exit 3":
		return "x", 3
	}
	return "sh: " + cmd + ": not found\r\n", 127
}

// serve serves f on a socket of its own and returns the endpoint.
func serve(t *testing.T, f *fakeShell) string {
	t.Helper()
	endpoint := "unix://" + filepath.Join(t.TempDir(), "machine.sock")
	lis, err := socket.Listen(endpoint)
	if err != nil {
		t.Fatal(err)
	}
	srv := grpc.NewServer()
	machinev1alpha1.RegisterMachineRuntimeServer(srv, f)
	go func() { _ = srv.Serve(lis) }()
	t.Cleanup(srv.Stop)
	return endpoint
}

func client(t *testing.T, f *fakeShell) machinev1alpha1.MachineRuntimeClient {
	t.Helper()
	conn, err := socket.Dial(serve(t, f))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return machinev1alpha1.NewMachineRuntimeClient(conn)
}

var ref = &machinev1alpha1.MachineRef{Id: "inst", MachineId: "mach", Epoch: 2}

func TestSessionWaitsForTheShellThenRunsTheCommandOnce(t *testing.T) {
	f := &fakeShell{want: ref, ignoreReady: 2}
	c := client(t, f)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	body, rc, err := session(ctx, c, ref, "echo hello", "n1", 50*time.Millisecond)
	if err != nil || body != "hello\n" || rc != 0 {
		t.Fatalf("session = %q, %d, %v; want %q, 0", body, rc, err, "hello\n")
	}
	// The session waits for the server to end the stream.
	if starts, ends, _ := f.counts(); starts != 1 || ends != 1 {
		t.Errorf("after the first session: %d starts, %d ends; want 1 and 1", starts, ends)
	}
	body, rc, err = session(ctx, c, ref, "printf x; exit 3", "n2", 50*time.Millisecond)
	if err != nil || body != "x" || rc != 3 {
		t.Fatalf("session = %q, %d, %v; want %q, 3", body, rc, err, "x")
	}
	// Each session's ^C comes first, at the prompt.
	if starts, ends, intr := f.counts(); starts != 2 || ends != 2 || !slices.Equal(intr, []string{"", ""}) {
		t.Errorf("after two sessions: %d starts, %d ends, interrupts %q; want 2, 2, two at the prompt", starts, ends, intr)
	}
}

func TestSessionReportsARefusedStart(t *testing.T) {
	f := &fakeShell{want: ref}
	c := client(t, f)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	stale := &machinev1alpha1.MachineRef{Id: "inst", MachineId: "mach", Epoch: 1}
	_, _, err := session(ctx, c, stale, "echo hello", "n3", 50*time.Millisecond)
	if err == nil || !strings.Contains(err.Error(), "wrong ref") || typed(err) {
		t.Fatalf("session with a stale epoch = %v (typed %v); want the server's refusal, nothing typed", err, typed(err))
	}
	if starts, _, _ := f.counts(); starts != 1 {
		t.Errorf("a refusal with an ERI reason was retried: %d starts", starts)
	}
}

// Another session that takes over ends this one, and never has the command typed twice: it
// may have run once it was typed, and has not before.
func TestSessionThatIsTakenOver(t *testing.T) {
	for _, tc := range []struct {
		name, command string
		early, typed  bool
		status        int
	}{
		{"in the middle of the command", "taken over", false, true, exitConsole},
		{"before the command", "echo hello", true, false, exitNotTyped},
	} {
		f := &fakeShell{want: ref, takenEarly: tc.early}
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		_, _, err := session(ctx, client(t, f), ref, tc.command, "n5", 50*time.Millisecond)
		cancel()
		if eristatus.Reason(err) != eristatus.ReasonConsoleTakenOver || typed(err) != tc.typed {
			t.Errorf("%s: session = %v (typed %v); want the takeover, typed %v", tc.name, err, typed(err), tc.typed)
		}
		if starts, _, _ := f.counts(); starts != 1 {
			t.Errorf("%s: %d sessions; want 1", tc.name, starts)
		}
		args := []string{"--endpoint", serve(t, &fakeShell{want: ref, takenEarly: tc.early}), "--id", "inst", "--machine-id", "mach", "--epoch", "2", "--timeout", "10s", "--", tc.command}
		if got := run(args); got != tc.status {
			t.Errorf("%s: e2e-console ends with %d, want %d", tc.name, got, tc.status)
		}
	}
}

func TestSessionTimesOutWithTheOutput(t *testing.T) {
	c := client(t, &fakeShell{want: ref, ignoreReady: 1 << 30})
	ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()
	_, _, err := session(ctx, c, ref, "echo hello", "n4", 50*time.Millisecond)
	if err == nil || !strings.Contains(err.Error(), `echo "E2E""Rn4"`) || !errors.Is(err, context.DeadlineExceeded) || typed(err) {
		t.Fatalf("session against a shell that never answers = %v (typed %v); want a timeout showing the console's output, nothing typed", err, typed(err))
	}
}

func TestSessionInterruptsACommandThatTimesOut(t *testing.T) {
	f := &fakeShell{want: ref}
	c := client(t, f)
	ctx, cancel := context.WithTimeout(t.Context(), 500*time.Millisecond)
	defer cancel()
	_, _, err := session(ctx, c, ref, "hang", "n6", 50*time.Millisecond)
	if !errors.Is(err, context.DeadlineExceeded) || !typed(err) {
		t.Fatalf("session of a command that never ends = %v (typed %v); want a timeout after typing", err, typed(err))
	}
	if starts, ends, intr := f.counts(); starts != 1 || ends != 1 || !slices.Equal(intr, []string{"", "hang"}) {
		t.Errorf("%d starts, %d ends, interrupts %q; want 1, 1 and the command interrupted", starts, ends, intr)
	}
}

// A deadline that passes after the end marker came, before the session
// looked at it, is no timeout: the command ran, and its result stands.
func TestSessionReturnsAResultThatCameBeforeTheDeadline(t *testing.T) {
	for i := range 5 {
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		f := &fakeShell{want: ref, afterEnd: cancel}
		c := client(t, f)
		body, rc, err := session(ctx, c, ref, "late", "n9", 50*time.Millisecond)
		cancel()
		if err != nil || body != "late\n" || rc != 0 {
			t.Fatalf("run %d: session whose deadline passed after the end marker = %q, %d, %v; want %q, 0", i, body, rc, err, "late\n")
		}
		if _, _, intr := f.counts(); !slices.Equal(intr, []string{""}) {
			t.Errorf("run %d: interrupts %q; want only the first ^C, at the prompt", i, intr)
		}
	}
}

func TestSessionClearsAStuckShell(t *testing.T) {
	c := client(t, &fakeShell{want: ref, stuck: true})
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	body, rc, err := session(ctx, c, ref, "echo hello", "n7", 50*time.Millisecond)
	if err != nil || body != "hello\n" || rc != 0 {
		t.Fatalf("session against a shell waiting for the rest of a line = %q, %d, %v; want %q, 0", body, rc, err, "hello\n")
	}
}

func TestSessionReportsTheStatusOfAClosedConsole(t *testing.T) {
	for i := range 5 {
		c := client(t, &fakeShell{want: ref})
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		_, _, err := session(ctx, c, ref, "poweroff", "n8", 50*time.Millisecond)
		cancel()
		if status.Code(err) != codes.NotFound || !strings.Contains(err.Error(), "deleted") || !typed(err) {
			t.Fatalf("run %d: session whose console ends = %v (typed %v); want the server's NotFound, after typing", i, err, typed(err))
		}
	}
}

func TestRunExitStatus(t *testing.T) {
	endpoint := serve(t, &fakeShell{want: ref})
	args := func(epoch, timeout string, command ...string) []string {
		return append([]string{"--endpoint", endpoint, "--id", "inst", "--machine-id", "mach", "--epoch", epoch, "--timeout", timeout, "--"}, command...)
	}
	for _, tc := range []struct {
		name string
		args []string
		want int
	}{
		{"the command's status", args("2", "10s", "printf", "x;", "exit", "3"), 3},
		{"refused: nothing typed", args("1", "10s", "echo", "hello"), exitNotTyped},
		{"no runtime: nothing typed", []string{"--endpoint", "unix://" + filepath.Join(t.TempDir(), "none.sock"), "--id", "inst", "--machine-id", "mach", "--epoch", "2", "--timeout", "2s", "--", "true"}, exitNotTyped},
		{"timed out after typing", args("2", "500ms", "hang"), exitConsole},
		{"a control byte", args("2", "10s", "echo\ta"), exitConsole},
	} {
		if got := run(tc.args); got != tc.want {
			t.Errorf("%s: run = %d, want %d", tc.name, got, tc.want)
		}
	}
}
