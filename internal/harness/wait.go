// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package harness

import (
	"context"
	"fmt"
	"time"
)

// Wait calls cond every interval until it reports done, timeout passes or
// ctx ends. cond gets a context that ends with the timeout. The error
// names what was awaited and carries cond's last error.
func Wait(ctx context.Context, timeout, interval time.Duration, what string, cond func(context.Context) (bool, error)) error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var last error
	for {
		done, err := cond(ctx)
		if err == nil && done {
			return nil
		}
		if err != nil {
			last = err
		}
		select {
		case <-ctx.Done():
			if last != nil {
				return fmt.Errorf("waiting %v for %s: %w (last error: %v)", timeout, what, ctx.Err(), last)
			}
			return fmt.Errorf("waiting %v for %s: %w", timeout, what, ctx.Err())
		case <-time.After(interval):
		}
	}
}
