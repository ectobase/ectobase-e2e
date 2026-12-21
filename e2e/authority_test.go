// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

//go:build e2e

package e2e

import (
	"fmt"
	"testing"
	"time"

	"github.com/ectobase/ectobase-e2e/internal/harness"
)

// authority is cell c's execution authority, read through its
// cell-apiserver (nil when its broker recorded none).
func authority(t *testing.T, c *harness.Cell) *harness.CellAuthority {
	t.Helper()
	a, err := env.CellAuthorityOf(ctx, c)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

// waitAuthority waits up to timeout until cell c holds a usable execution
// authority, and returns it.
func waitAuthority(t *testing.T, c *harness.Cell, timeout time.Duration) *harness.CellAuthority {
	t.Helper()
	var a *harness.CellAuthority
	eventually(t, timeout, c.Name+"'s execution authority", func() (bool, string, error) {
		var err error
		a, err = env.CellAuthorityOf(ctx, c)
		return err == nil && a.Valid(time.Now()), a.String(), err
	})
	return a
}

// authorityExpired waits up to timeout until cell c's execution authority
// ran out (its validUntil passed) without a revocation, and returns it.
func authorityExpired(t *testing.T, c *harness.Cell, timeout time.Duration) *harness.CellAuthority {
	t.Helper()
	var a *harness.CellAuthority
	eventually(t, timeout, c.Name+"'s execution authority to run out", func() (bool, string, error) {
		var err error
		if a, err = env.CellAuthorityOf(ctx, c); err != nil {
			return false, "", err
		}
		if a != nil && a.RevokedLoss != "" {
			return false, "", fmt.Errorf("%s's authority is revoked, not run out: %s", c.Name, a)
		}
		until := a.Until()
		return !until.IsZero() && time.Now().After(until), a.String(), nil
	})
	return a
}

// authorityRevoked waits up to timeout until cell c's execution authority
// is revoked for loss, and returns it.
func authorityRevoked(t *testing.T, c *harness.Cell, loss string, timeout time.Duration) *harness.CellAuthority {
	t.Helper()
	var a *harness.CellAuthority
	eventually(t, timeout, fmt.Sprintf("%s's execution authority to be revoked for loss %s", c.Name, loss), func() (bool, string, error) {
		var err error
		if a, err = env.CellAuthorityOf(ctx, c); err != nil {
			return false, "", err
		}
		return a != nil && a.RevokedLoss == loss && a.ValidUntil == "", a.String(), nil
	})
	return a
}

// cellHeartbeat is cell c's heartbeat Lease in central.
func cellHeartbeat(t *testing.T, c *harness.Cell) harness.Lease {
	t.Helper()
	var l harness.Lease
	if err := env.Get(ctx, &l, "-n", harness.CellNamespace, harness.ResLease, harness.CellLease(c.Name)); err != nil {
		t.Fatal(err)
	}
	return l
}

// computeCell is central's ComputeCell of cell c.
func computeCell(t *testing.T, c *harness.Cell) harness.ComputeCell {
	t.Helper()
	var cc harness.ComputeCell
	if err := env.Get(ctx, &cc, harness.ResComputeCell, c.Name); err != nil {
		t.Fatal(err)
	}
	return cc
}

// powerCycle powers Machine name off and on again; it must come back on
// host, rebooted (a new boot id), with its address.
func powerCycle(t *testing.T, name, host string) {
	t.Helper()
	g := guest(t, name)
	boot := bootID(t, g)
	ip, mac := address(t, g)
	setPower(t, name, "Off")
	waitMachine(t, name, 5*time.Minute, name+" to stop", func(m harness.Machine) (bool, error) {
		return m.Status.State == "Stopped", nil
	})
	setPower(t, name, "On")
	waitMachine(t, name, 5*time.Minute, name+" to run again on "+host, running(host))
	g = guest(t, name)
	if id := bootID(t, g); id == boot {
		t.Fatalf("%s kept its boot id %s across the power cycle: it never rebooted", name, boot)
	}
	if i, m := address(t, g); i != ip || m != mac {
		t.Errorf("after the power cycle %s has %s and %s, want %s and %s", name, i, m, ip, mac)
	}
}
