// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package harness

import (
	"errors"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestRunTimeout(t *testing.T) {
	for _, tc := range []struct {
		env     string
		want    time.Duration
		wantErr bool
	}{
		{"", DefaultRunTimeout, false},
		{"90s", 90 * time.Second, false},
		{"2h", 2 * time.Hour, false},
		{"abc", 0, true},
		{"0s", 0, true},
		{"-5m", 0, true},
	} {
		t.Setenv("E2E_TIMEOUT", tc.env)
		got, err := RunTimeout()
		if (err != nil) != tc.wantErr || got != tc.want {
			t.Errorf("E2E_TIMEOUT=%q: RunTimeout() = %v, %v; want %v, error %v", tc.env, got, err, tc.want, tc.wantErr)
		}
		if err != nil && !strings.Contains(err.Error(), "E2E_TIMEOUT") {
			t.Errorf("E2E_TIMEOUT=%q: the error %q does not name the variable", tc.env, err)
		}
	}
}

// go test's -timeout must leave TestMain the run, the watchdog's grace,
// the logs and Down before the go command kills the binary.
func TestGoTestTimeoutCoversTheCleanup(t *testing.T) {
	run := 120 * time.Minute
	got := GoTestTimeout(run)
	if min := run + WatchdogGrace + LogsTimeout + DownTimeout; got <= min {
		t.Fatalf("GoTestTimeout(%v) = %v; want more than %v", run, got, min)
	}
}

func TestWatchdogFiresWhenNotFinished(t *testing.T) {
	fired := make(chan struct{})
	w := StartWatchdog(10*time.Millisecond, func() { close(fired) })
	select {
	case <-fired:
	case <-time.After(5 * time.Second):
		t.Fatal("the watchdog did not fire")
	}
	if w.Finish() {
		t.Error("Finish after the watchdog fired = true; want false")
	}
}

func TestWatchdogFinishedInTimeNeverFires(t *testing.T) {
	var fired atomic.Bool
	w := StartWatchdog(50*time.Millisecond, func() { fired.Store(true) })
	if !w.Finish() {
		t.Fatal("Finish before the deadline = false; want true")
	}
	time.Sleep(150 * time.Millisecond)
	if fired.Load() {
		t.Error("the watchdog fired after Finish")
	}
}

// Finish waits while the watchdog's function runs: the caller must not
// start its own cleanup next to the watchdog's.
func TestWatchdogFinishWaitsForTheFiring(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	w := StartWatchdog(time.Millisecond, func() { close(started); <-release })
	<-started
	done := make(chan bool)
	go func() { done <- w.Finish() }()
	select {
	case <-done:
		t.Fatal("Finish returned while the watchdog's function ran")
	case <-time.After(100 * time.Millisecond):
	}
	close(release)
	if <-done {
		t.Error("Finish = true after the watchdog fired")
	}
}

func TestCatchPanic(t *testing.T) {
	if err := CatchPanic(func() {}); err != nil {
		t.Errorf("CatchPanic(no panic) = %v", err)
	}
	err := CatchPanic(func() { panicHere() })
	if err == nil {
		t.Fatal("CatchPanic(a panic) = nil")
	}
	if !strings.Contains(err.Error(), "boom") || !strings.Contains(err.Error(), "panicHere") {
		t.Errorf("CatchPanic's error %q lacks the value or the panicking frame", err)
	}
	err = CatchPanic(func() { panic(errors.New("an error value")) })
	if err == nil || !strings.Contains(err.Error(), "an error value") {
		t.Errorf("CatchPanic(panic(error)) = %v", err)
	}
}

// A runtime.Goexit (what t.Fatal does) is no panic: CatchPanic lets it
// go on and returns nothing.
func TestCatchPanicLetsGoexitThrough(t *testing.T) {
	returned, exited := make(chan error, 1), make(chan struct{})
	go func() {
		defer close(exited)
		returned <- CatchPanic(func() { runtime.Goexit() })
	}()
	<-exited
	select {
	case err := <-returned:
		t.Errorf("CatchPanic returned %v after a Goexit; want the goroutine to end", err)
	default:
	}
}

func panicHere() { panic("boom") }
