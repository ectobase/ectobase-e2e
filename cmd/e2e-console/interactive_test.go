// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"io"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	machinev1alpha1 "github.com/ectobase/ectobase/eri/gen/ectobase/eri/machine/v1alpha1"
)

// What is typed reaches the guest, ^C too, and ctrl-] ends the session. What follows it is
// not sent.
func TestInteractive(t *testing.T) {
	ref := &machinev1alpha1.MachineRef{Id: "i", MachineId: "m", Epoch: 2}
	f := &fakeShell{want: proto.CloneOf(ref)}
	c := client(t, f)
	in, keys := io.Pipe()
	var out bytes.Buffer
	ended := make(chan error, 1)
	go func() { ended <- interactive(context.Background(), c, ref, in, &out) }()
	for _, k := range []string{"ls\n", "\x03", "exit\x1dnot sent\n"} {
		if _, err := io.WriteString(keys, k); err != nil {
			t.Fatal(err)
		}
	}
	select {
	case err := <-ended:
		if err != nil {
			t.Errorf("interactive: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("ctrl-] did not end the session")
	}
	if got := out.String(); !strings.Contains(got, "ls\r\n") || strings.Contains(got, "not sent") {
		t.Errorf("the terminal shows %q", got)
	}
	if _, _, interrupts := f.counts(); len(interrupts) != 1 {
		t.Errorf("the guest saw %d ^C, want 1", len(interrupts))
	}
}

func TestInteractiveSaysThatTheConsoleIsBusy(t *testing.T) {
	ref := &machinev1alpha1.MachineRef{Id: "i", MachineId: "m", Epoch: 2}
	in, keys := io.Pipe()
	defer func() { _ = keys.Close() }()
	err := interactive(context.Background(), client(t, &fakeShell{want: proto.CloneOf(ref), busy: 1}), ref, in, io.Discard)
	if err == nil || !busy(err) {
		t.Errorf("a console with another session: %v", err)
	}
}
