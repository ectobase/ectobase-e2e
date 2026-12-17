// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package harness

import (
	"fmt"
	"os"
	"runtime/debug"
	"sync"
	"time"
)

// DefaultRunTimeout is the suite's time for Up and the scenarios when
// E2E_TIMEOUT is not set (make e2e sets it, to the same default).
const DefaultRunTimeout = 120 * time.Minute

// LogsTimeout bounds the collection of a failure's logs.
const LogsTimeout = 10 * time.Minute

// WatchdogGrace is how long after its deadline TestMain waits for the
// scenarios to return before its watchdog removes the environment itself.
const WatchdogGrace = 5 * time.Minute

// goTestMargin is go test's slack beyond the run, the watchdog's grace,
// the logs and Down.
const goTestMargin = 5 * time.Minute

// RunTimeout is the time E2E_TIMEOUT gives Up and the scenarios together
// (DefaultRunTimeout when it is not set).
func RunTimeout() (time.Duration, error) {
	v := os.Getenv("E2E_TIMEOUT")
	if v == "" {
		return DefaultRunTimeout, nil
	}
	d, err := time.ParseDuration(v)
	if err != nil || d <= 0 {
		return 0, fmt.Errorf("E2E_TIMEOUT=%q is not a positive duration (such as 120m)", v)
	}
	return d, nil
}

// GoTestTimeout is go test's -timeout for a run of the given length. The
// go command kills the test binary (SIGQUIT, then SIGKILL) one minute
// after this from the binary's start, and the testing package's own alarm
// counts it from m.Run; either must come only after TestMain's deadline,
// its watchdog's grace, the logs and Down, so that TestMain always
// removes the environment itself.
func GoTestTimeout(run time.Duration) time.Duration {
	return run + WatchdogGrace + LogsTimeout + DownTimeout + goTestMargin
}

// Watchdog runs a function once after a delay, unless Finish came first.
type Watchdog struct {
	mu    sync.Mutex
	done  bool
	fired bool
	timer *time.Timer
}

// StartWatchdog runs fire after d unless Finish is called before. fire
// runs with the watchdog locked: a Finish meanwhile waits for it.
func StartWatchdog(d time.Duration, fire func()) *Watchdog {
	w := &Watchdog{}
	w.timer = time.AfterFunc(d, func() {
		w.mu.Lock()
		defer w.mu.Unlock()
		if w.done {
			return
		}
		w.fired = true
		fire()
	})
	return w
}

// Finish stops the watchdog. It reports whether the caller is first: false
// means the watchdog fired (and Finish waited for its function to end).
func (w *Watchdog) Finish() bool {
	w.timer.Stop()
	w.mu.Lock()
	defer w.mu.Unlock()
	w.done = true
	return !w.fired
}

// CatchPanic runs f and turns a panic into an error with the panic's value
// and stack. A runtime.Goexit (t.Fatal) is no panic and goes on.
func CatchPanic(f func()) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("panic: %v\n%s", r, debug.Stack())
		}
	}()
	f()
	return nil
}
