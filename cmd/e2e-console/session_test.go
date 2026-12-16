// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"errors"
	"io"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	machinev1alpha1 "github.com/ectobase/ectobase/eri/gen/ectobase/eri/machine/v1alpha1"
	"github.com/ectobase/ectobase/eri/socket"
)

var (
	readyRE   = regexp.MustCompile(`^echo "E2E""R(\w+)"$`)
	commandRE = regexp.MustCompile(`^echo "E2E""B(\w+)"; \( (.*) \); echo "E2E""E\w+ rc=\$\?"$`)
)

// fakeShell is a MachineRuntime whose Exec is a guest's serial console
// with a shell: it echoes each typed line (as a tty does) and answers the
// suite's markers. It drops the first ignoreReady ready lines, as a guest
// still booting drops input.
type fakeShell struct {
	machinev1alpha1.UnimplementedMachineRuntimeServer
	want        *machinev1alpha1.MachineRef
	ignoreReady int
}

func (f *fakeShell) Exec(stream grpc.BidiStreamingServer[machinev1alpha1.ExecRequest, machinev1alpha1.ExecResponse]) error {
	first, err := stream.Recv()
	if err != nil {
		return err
	}
	if !proto.Equal(first.GetStart().GetRef(), f.want) {
		return status.Error(codes.FailedPrecondition, "wrong ref")
	}
	send := func(s string) error { return stream.Send(&machinev1alpha1.ExecResponse{Stdout: []byte(s)}) }
	buf := ""
	for {
		msg, err := stream.Recv()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		buf += string(msg.GetStdin())
		for {
			line, rest, ok := strings.Cut(buf, "\n")
			if !ok {
				break
			}
			buf = rest
			if err := send(line + "\r\n"); err != nil {
				return err
			}
			if m := readyRE.FindStringSubmatch(line); m != nil {
				if f.ignoreReady > 0 {
					f.ignoreReady--
					continue
				}
				if err := send("E2ER" + m[1] + "\r\n"); err != nil {
					return err
				}
			} else if m := commandRE.FindStringSubmatch(line); m != nil {
				out, rc := fakeRun(m[2])
				if err := send("E2EB" + m[1] + "\r\n" + out + "E2EE" + m[1] + " rc=" + strconv.Itoa(rc) + "\r\n/ # "); err != nil {
					return err
				}
			}
		}
	}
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

func serve(t *testing.T, f *fakeShell) machinev1alpha1.MachineRuntimeClient {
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
	conn, err := socket.Dial(endpoint)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return machinev1alpha1.NewMachineRuntimeClient(conn)
}

func TestSessionWaitsForTheShellThenRunsTheCommandOnce(t *testing.T) {
	ref := &machinev1alpha1.MachineRef{Id: "inst", MachineId: "mach", Epoch: 2}
	c := serve(t, &fakeShell{want: ref, ignoreReady: 2})
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	body, rc, err := session(ctx, c, ref, "echo hello", "n1", 50*time.Millisecond)
	if err != nil || body != "hello\n" || rc != 0 {
		t.Fatalf("session = %q, %d, %v; want %q, 0", body, rc, err, "hello\n")
	}
	body, rc, err = session(ctx, c, ref, "printf x; exit 3", "n2", 50*time.Millisecond)
	if err != nil || body != "x" || rc != 3 {
		t.Fatalf("session = %q, %d, %v; want %q, 3", body, rc, err, "x")
	}
}

func TestSessionReportsARefusedStart(t *testing.T) {
	c := serve(t, &fakeShell{want: &machinev1alpha1.MachineRef{Id: "inst", MachineId: "mach", Epoch: 2}})
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	stale := &machinev1alpha1.MachineRef{Id: "inst", MachineId: "mach", Epoch: 1}
	if _, _, err := session(ctx, c, stale, "echo hello", "n3", 50*time.Millisecond); err == nil || !strings.Contains(err.Error(), "wrong ref") {
		t.Fatalf("session with a stale epoch = %v; want the server's refusal", err)
	}
}

func TestSessionTimesOutWithTheOutput(t *testing.T) {
	ref := &machinev1alpha1.MachineRef{Id: "inst", MachineId: "mach", Epoch: 2}
	c := serve(t, &fakeShell{want: ref, ignoreReady: 1 << 30})
	ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()
	_, _, err := session(ctx, c, ref, "echo hello", "n4", 50*time.Millisecond)
	if err == nil || !strings.Contains(err.Error(), `echo "E2E""Rn4"`) {
		t.Fatalf("session against a shell that never answers = %v; want a timeout showing the console's output", err)
	}
}
