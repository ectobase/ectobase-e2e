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

// Step is one part of Up.
type Step struct {
	Name string
	Run  func(context.Context, *Env, *Nix) error
}

// UpSteps are Up's steps, in order.
var UpSteps = []Step{
	{"build", BuildAll},
	{"modules", LoadModules},
}

// Up checks the host (Preflight), then makes the environment step by
// step, saving what it made in the state directory as it goes. On an
// error other than ErrPreflight the caller runs Down.
func Up(ctx context.Context, repo string) (*Env, error) {
	if err := Preflight(ctx, repo); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrPreflight, err)
	}
	e, err := NewEnv(repo)
	if err != nil {
		return nil, err
	}
	n := NewNix(repo)
	for _, s := range UpSteps {
		start := time.Now()
		log.Printf("up: %s", s.Name)
		if err := s.Run(ctx, e, n); err != nil {
			return e, fmt.Errorf("up: %s: %w", s.Name, err)
		}
		log.Printf("up: %s done in %s", s.Name, time.Since(start).Round(time.Second))
	}
	return e, nil
}
