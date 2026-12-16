// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package harness

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestWaitPollsUntilDone(t *testing.T) {
	n := 0
	err := Wait(t.Context(), time.Second, time.Millisecond, "three calls", func(context.Context) (bool, error) {
		n++
		return n == 3, nil
	})
	if err != nil || n != 3 {
		t.Fatalf("Wait = %v after %d calls; want nil after 3", err, n)
	}
}

func TestWaitTimesOutWithTheLastError(t *testing.T) {
	err := Wait(t.Context(), 50*time.Millisecond, 5*time.Millisecond, "the impossible", func(context.Context) (bool, error) {
		return false, errors.New("still broken")
	})
	if err == nil || !strings.Contains(err.Error(), "the impossible") || !strings.Contains(err.Error(), "still broken") {
		t.Fatalf("Wait = %v; want a timeout naming what and the last error", err)
	}
}

// An attempt that the end of the wait cuts short says nothing about what
// was awaited: the error keeps the earlier, informative one, and Wait
// returns at once when its parent context ends.
func TestWaitKeepsTheInformativeErrorOnCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	n := 0
	start := time.Now()
	err := Wait(ctx, time.Minute, time.Millisecond, "the thing", func(ctx context.Context) (bool, error) {
		n++
		if n == 1 {
			return false, errors.New("informative")
		}
		cancel()
		<-ctx.Done()
		return false, ctx.Err()
	})
	if took := time.Since(start); took > time.Second {
		t.Errorf("Wait took %v after its parent was cancelled", took)
	}
	if err == nil || !strings.Contains(err.Error(), "informative") || !errors.Is(err, context.Canceled) {
		t.Fatalf("Wait = %v; want context.Canceled with the last error \"informative\"", err)
	}
}

// A later attempt that succeeds without being done clears an earlier
// error: it no longer describes the state.
func TestWaitForgetsAnErrorAfterASuccessfulAttempt(t *testing.T) {
	n := 0
	err := Wait(t.Context(), 50*time.Millisecond, 5*time.Millisecond, "the thing", func(context.Context) (bool, error) {
		n++
		if n == 1 {
			return false, errors.New("transient")
		}
		return false, nil
	})
	if err == nil || strings.Contains(err.Error(), "transient") {
		t.Fatalf("Wait = %v; want a timeout without the stale error", err)
	}
}

// An error marked with StopWaiting ends the wait at once: what is awaited
// can no longer happen (a container exited).
func TestWaitStopsOnAStopError(t *testing.T) {
	cause := errors.New("the container exited")
	n := 0
	start := time.Now()
	err := Wait(t.Context(), time.Minute, time.Millisecond, "the container", func(context.Context) (bool, error) {
		n++
		if n == 2 {
			return false, StopWaiting(cause)
		}
		return false, nil
	})
	if !errors.Is(err, cause) || !strings.Contains(err.Error(), "the container") || n != 2 || time.Since(start) > 10*time.Second {
		t.Fatalf("Wait = %v after %d calls; want the stop error, naming what, after 2", err, n)
	}
}
