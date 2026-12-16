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
