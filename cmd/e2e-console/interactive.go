// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	machinev1alpha1 "github.com/ectobase/ectobase/eri/gen/ectobase/eri/machine/v1alpha1"
)

// leaveKey is ctrl-], which ends an interactive session, as in telnet and virsh.
const leaveKey = 0x1d

// interactive connects in and out with the machine's console until leaveKey is typed, in
// ends, or the server ends the session (the machine is gone or stopped). in is a
// terminal in raw mode: every other key goes to the guest, ^C too. It types a newline
// first, so that the guest's shell shows its prompt.
func interactive(ctx context.Context, c machinev1alpha1.MachineRuntimeClient, ref *machinev1alpha1.MachineRef, in io.Reader, out io.Writer) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stream, err := c.Exec(ctx)
	if err != nil {
		return err
	}
	if err := stream.Send(&machinev1alpha1.ExecRequest{Input: &machinev1alpha1.ExecRequest_Start{Start: &machinev1alpha1.ExecStart{Ref: ref}}}); err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	received := make(chan error, 1)
	go func() {
		for {
			resp, err := stream.Recv()
			if err == nil {
				_, err = out.Write(resp.GetStdout())
			}
			if err != nil {
				received <- err
				return
			}
		}
	}()
	typed := make(chan error, 1)
	go func() {
		send := func(b []byte) error {
			return stream.Send(&machinev1alpha1.ExecRequest{Input: &machinev1alpha1.ExecRequest_Stdin{Stdin: b}})
		}
		err := send([]byte("\n"))
		buf := make([]byte, 1024)
		for err == nil {
			var n int
			n, err = in.Read(buf)
			b := buf[:n]
			if i := bytes.IndexByte(b, leaveKey); i >= 0 {
				b, err = b[:i], io.EOF
			}
			if len(b) > 0 {
				if serr := send(bytes.Clone(b)); serr != nil {
					return // the server ended the session: received says why
				}
			}
		}
		typed <- err
	}()
	select {
	case err = <-received:
	case err = <-typed:
		// The server releases the console once it saw the end. A new session is refused
		// until then.
		_ = stream.CloseSend()
		select {
		case <-received: //nolint:errcheck // the session is over either way
		case <-time.After(slack):
		}
	}
	if err != nil && !errors.Is(err, io.EOF) {
		return fmt.Errorf("the console closed: %w", err)
	}
	return nil
}
