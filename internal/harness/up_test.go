// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package harness

import (
	"context"
	"errors"
	"testing"
)

func TestRunStepsStopsWhenTheContextEnds(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	ran := []string{}
	step := func(name string, f func()) Step {
		return Step{name, func(context.Context, *Env, *Nix) error { ran = append(ran, name); f(); return nil }}
	}
	err := runSteps(ctx, &Env{}, nil, []Step{step("one", func() {}), step("two", cancel), step("three", func() {})})
	if !errors.Is(err, context.Canceled) || len(ran) != 2 {
		t.Errorf("runSteps with a cancel in step two = %v after %v; want context.Canceled after one and two", err, ran)
	}
	ctx, cancel = context.WithCancel(t.Context())
	ran = nil
	if err := runSteps(ctx, &Env{}, nil, []Step{step("last", cancel)}); !errors.Is(err, context.Canceled) {
		t.Errorf("runSteps with a cancel in its last, successful step = %v; want context.Canceled", err)
	}
}

func TestPreflightErrorIsErrPreflight(t *testing.T) {
	err := error(preflightError{errors.New("preflight failed:\n  - x")})
	if !errors.Is(err, ErrPreflight) || err.Error() != "preflight failed:\n  - x" {
		t.Errorf("preflightError = %q, Is(ErrPreflight) %v; want the report alone, and true", err, errors.Is(err, ErrPreflight))
	}
}
