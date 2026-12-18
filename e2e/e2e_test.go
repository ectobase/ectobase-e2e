// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

//go:build e2e

package e2e

import (
	"slices"
	"testing"

	"github.com/ectobase/ectobase-e2e/internal/harness"
)

// TestE2E runs the scenarios in order on one environment; each builds on
// the state the one before leaves, so the first failure ends the run.
func TestE2E(t *testing.T) {
	for _, sc := range []struct {
		name string
		run  func(*testing.T)
	}{
		{"Environment", testEnvironment},
		{"GoldenPath", testGoldenPath},
		{"LiveMigration", testLiveMigration},
		{"DrainOffline", testDrainOffline},
		{"OfflineMigration", testOfflineMigration},
		{"RegionalLoss", testRegionalLoss},
		{"HostLoss", testHostLoss},
		{"PoolLoss", testPoolLoss},
		{"Cleanup", testCleanup},
	} {
		if !t.Run(sc.name, failOnPanic(sc.run)) {
			t.Fatalf("%s failed; the later scenarios build on it", sc.name)
		}
	}
}

// failOnPanic turns a panic in a scenario into a failure with its stack.
// A panic that reaches the testing package ends the process at once,
// without TestMain's Down; a failure lets m.Run return to it. (A panic on
// another goroutine still ends the process; make e2e's own Down is for
// that.)
func failOnPanic(run func(*testing.T)) func(*testing.T) {
	return func(t *testing.T) {
		if err := harness.CatchPanic(func() { run(t) }); err != nil {
			t.Fatal(err)
		}
	}
}

// testEnvironment checks what the scenarios assume of the environment:
// every host Ready, reporting its node IP (the address a Fence cuts off),
// and pool-a offering more room than pool-b, so that the scheduler puts
// the Machines on pool-a (D19).
func testEnvironment(t *testing.T) {
	for _, pc := range harness.PoolClusters {
		for _, w := range harness.Workers(pc) {
			var h harness.Host
			if err := env.CellGet(ctx, pc, &h, harness.ResHost, w); err != nil {
				t.Fatal(err)
			}
			if !harness.IsTrue(h.Status.Conditions, "Ready") {
				t.Errorf("host %s is not Ready: %+v", w, h.Status.Conditions)
			}
			if !slices.Contains(h.Status.Addresses, env.NodeIPs[w]) {
				t.Errorf("host %s reports %v; its node IP %s must be among them (address fencing)", w, h.Status.Addresses, env.NodeIPs[w])
			}
		}
	}
	var a, b harness.MachinePool
	if err := env.Get(ctx, central, &a, harness.ResMachinePool, "pool-a"); err != nil {
		t.Fatal(err)
	}
	if err := env.Get(ctx, central, &b, harness.ResMachinePool, "pool-b"); err != nil {
		t.Fatal(err)
	}
	if ra, rb := a.Allocatable(harness.MachineClass), b.Allocatable(harness.MachineClass); ra <= rb {
		t.Fatalf("pool-a offers %d, pool-b %d; the scenarios need the Machines on pool-a", ra, rb)
	}
}
