// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package harness

import (
	"context"
	"errors"
	"fmt"
	"log"
	"time"
)

// ErrPreflight is Up's refusal to start: nothing was made, so the caller
// must not run Down (it would remove stale state the user may want to
// look at first, and another run's).
var ErrPreflight = errors.New("preflight")

// preflightError is the preflight's report, which is ErrPreflight.
type preflightError struct{ err error }

func (p preflightError) Error() string        { return p.err.Error() }
func (p preflightError) Unwrap() error        { return p.err }
func (p preflightError) Is(target error) bool { return target == ErrPreflight }

// Step is one part of Up.
type Step struct {
	Name string
	Run  func(context.Context, *Env, *Nix) error
}

// UpSteps are Up's steps, in order.
var UpSteps = []Step{
	{"build", BuildAll},
	{"modules", LoadModules},
	{"cluster", CreateCluster},
	{"network", InstallNetwork},
	{"local disks", MakeLocalDisks},
	{"central endpoint", StartCentralEndpoint},
	{"ceph", StartCeph},
	{"registry", StartRegistry},
	{"images", LoadImages},
	{"cert-manager", InstallCertManager},
	{"console", InstallConsole},
	{"charts", InstallCharts},
	{"ready", WaitReady},
}

// Up checks the host (Preflight), then makes the environment step by
// step, saving what it made in the state directory as it goes. On an
// error other than ErrPreflight the caller runs Down.
func Up(ctx context.Context, repo string) (*Env, error) {
	if err := Preflight(ctx, repo); err != nil {
		return nil, preflightError{err}
	}
	live, err := LiveMigrationWanted()
	if err != nil {
		return nil, preflightError{err}
	}
	local, err := LocalEphemeralWanted()
	if err != nil {
		return nil, preflightError{err}
	}
	ovn, err := OVNWanted()
	if err != nil {
		return nil, preflightError{err}
	}
	e, err := NewEnv(repo)
	if err != nil {
		return nil, err
	}
	if live {
		log.Printf("up: %s=1: EXPERIMENTAL live migration on", LiveMigrationEnv)
		e.LiveMigration = true
	}
	e.LocalEphemeral, e.OVN = local, ovn
	if err := e.Save(); err != nil {
		return e, err
	}
	return e, runSteps(ctx, e, NewNix(repo), UpSteps)
}

// runSteps runs steps in order. It stops at the first error, and fails
// when ctx ends, also after a step that succeeded regardless (^C during
// a step with nothing to do must not end in "up: ok").
func runSteps(ctx context.Context, e *Env, n *Nix, steps []Step) error {
	for _, s := range steps {
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("up: before %s: %w", s.Name, err)
		}
		start := time.Now()
		log.Printf("up: %s", s.Name)
		stop := heartbeat("up: "+s.Name, start)
		err := s.Run(ctx, e, n)
		stop()
		if err != nil {
			return fmt.Errorf("up: %s: %w", s.Name, err)
		}
		log.Printf("up: %s done in %s", s.Name, time.Since(start).Round(time.Second))
	}
	// A step may succeed although ctx ended (nothing left to do).
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("up: %w", err)
	}
	return nil
}

// heartbeatEvery is how often a long step says that it is still running.
const heartbeatEvery = 2 * time.Minute

// heartbeat logs "<what> still running (<time>)" every heartbeatEvery
// until stop is called.
func heartbeat(what string, start time.Time) (stop func()) {
	done := make(chan struct{})
	go func() {
		t := time.NewTicker(heartbeatEvery)
		defer t.Stop()
		for {
			select {
			case <-done:
				return
			case <-t.C:
				log.Printf("%s still running (%s)", what, time.Since(start).Round(time.Second))
			}
		}
	}()
	return func() { close(done) }
}
