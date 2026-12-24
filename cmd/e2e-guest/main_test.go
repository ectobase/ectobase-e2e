// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ectobase/ectobase-e2e/internal/guestload"
)

// A writer's report names exactly the records that are on the disk.
func TestWrite(t *testing.T) {
	for name, load := range guestload.Loads {
		dev := filepath.Join(t.TempDir(), "disk")
		f, err := os.Create(dev)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = f.Close() }()
		if err := f.Truncate(guestload.Offset + 4<<20); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
		defer cancel()
		rep, err := write(ctx, 7, load, dev)
		if err != nil || rep.Error != "" || rep.Acked == 0 || rep.Acked != rep.Acks.Events {
			t.Fatalf("%s: %+v, %v", name, rep, err)
		}
		if _, err := f.Seek(guestload.Offset, io.SeekStart); err != nil {
			t.Fatal(err)
		}
		if lost, err := guestload.CheckStream(f, 7, rep.Acked); lost != 0 || err != nil {
			t.Errorf("%s: %d of %d records lost: %v", name, lost, rep.Acked, err)
		}
	}
}

// The peer sees an outage as long as the echo server is away.
func TestProbe(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	serve := func(d time.Duration) {
		sctx, stop := context.WithTimeout(ctx, d)
		defer stop()
		if err := echo(sctx); err != nil {
			t.Error(err)
		}
	}
	go func() {
		defer cancel()
		serve(300 * time.Millisecond)
		time.Sleep(300 * time.Millisecond)
		serve(300 * time.Millisecond)
	}()
	rep, err := probe(ctx, "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	if got := rep.Replies.Max(); got < 280 || got > 600 {
		t.Errorf("the longest time without an answer was %.0f ms, want about 300: %+v", got, rep)
	}
	if rep.Received >= rep.Sent || rep.LongestLost < 30 {
		t.Errorf("%d of %d answered, at most %d lost in a row", rep.Received, rep.Sent, rep.LongestLost)
	}
}
