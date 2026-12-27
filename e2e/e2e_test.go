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
// the state the one before leaves, so the first failure ends the run. Every Machine
// is delegated: central gives it to a cell, and the cell runs it.
func TestE2E(t *testing.T) {
	if env.LiveMigration {
		t.Fatalf("the suite tests the supported configuration; this environment was made with live migration (%s)", harness.LiveMigrationEnv)
	}
	runScenarios(t, []scenario{
		{"Environment", testEnvironment},
		{"GoldenPath", testGoldenPath},
		{"CellIsolation", testCellIsolation},
		{"DrainOffline", testDrainOffline},
		{"OfflineMigration", testOfflineMigration},
		{"SameHostRecovery", testSameHostRecovery},
		{"TwoNetworks", testTwoNetworks},
		{"ProviderIndependence", testProviderIndependence},
		{"CentralLoss", testCentralLoss},
		{"CellRecoversAlone", testCellRecoversAlone},
		{"HostLoss", testHostLoss},
		{"CellDisconnect", testCellDisconnect},
		{"Cleanup", testCleanup},
	})
}

// scenario is one named part of a run.
type scenario struct {
	name string
	run  func(*testing.T)
}

// runScenarios runs scenarios in order, up to the first failure.
func runScenarios(t *testing.T, scenarios []scenario) {
	t.Helper()
	for _, sc := range scenarios {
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
// every host Ready (read through its cell), reporting its node IP (the
// address that its volumes' credentials are good from), a host's certificate refused an unselected or
// another host's list of grant copies (cell-apiserver spec §8.3),
// each cell kept from its hosting Kubernetes by its egress policy
// (cellEgress), and cell-a offering more room than cell-b, so that the
// scheduler puts the Machines on cell-a (D19).
func testEnvironment(t *testing.T) {
	for _, c := range harness.Cells {
		for _, w := range c.Hosts {
			var h harness.Host
			if err := env.CellGet(ctx, c, &h, harness.ResHost, w); err != nil {
				t.Fatal(err)
			}
			if !harness.IsTrue(h.Status.Conditions, "Ready") {
				t.Errorf("host %s is not Ready: %+v", w, h.Status.Conditions)
			}
			if !slices.Contains(h.Status.Addresses, env.NodeIPs[w]) {
				t.Errorf("host %s reports %v; its node IP %s must be among them: a volume's credential works from there only", w, h.Status.Addresses, env.NodeIPs[w])
			}
		}
	}
	// A host's certificate lists grant copies only selected by its own host
	// label (cell-apiserver spec §4.5, §8.3).
	w := harness.CellA.Hosts[0]
	_, err := asHost(w, "get", harness.ResNetworkAttachment, "-A")
	refused(t, err, "Forbidden", "host "+w+" listing every grant copy of its cell")
	_, err = asHost(w, "get", harness.ResVolumeAttachment, "-A", "-l", "runtime.ectobase.dev/host="+otherCellAHost(t, w))
	refused(t, err, "Forbidden", "host "+w+" listing another host's grant copies")
	if out, err := asHost(w, "get", harness.ResNetworkAttachment, "-A", "-l", "runtime.ectobase.dev/host="+w); err != nil {
		t.Fatalf("host %s listing its own grant copies: %v\n%s", w, err, out)
	}
	cellEgress(t)
	var a, b harness.ComputeCell
	if err := env.Get(ctx, &a, harness.ResComputeCell, "cell-a"); err != nil {
		t.Fatal(err)
	}
	if err := env.Get(ctx, &b, harness.ResComputeCell, "cell-b"); err != nil {
		t.Fatal(err)
	}
	if ra, rb := a.Allocatable(harness.MachineClass), b.Allocatable(harness.MachineClass); ra <= rb {
		t.Fatalf("cell-a offers %d, cell-b %d; the scenarios need the Machines on cell-a", ra, rb)
	}
}

// cellEgress checks what the separate clusters used to prove: a cell
// depends on no Kubernetes but its own cell-apiserver and central at its
// external endpoint. From a pod in each cell's namespace, under the
// namespace's egress policy (harness.CellEgressPolicy): its own
// cell-apiserver and central's external endpoint answer;
// kubernetes.default.svc, the control plane's own address and central's
// in-cluster Service do not. The cell's agent alone reaches the hosting
// kube-apiserver, where it keeps the cell's certificate for central
// (harness.CellAgentEgressPolicy), and no other pod of a cell's control plane
// carries a ServiceAccount token.
func cellEgress(t *testing.T) {
	t.Helper()
	for _, c := range harness.Cells {
		if err := env.CheckCellEgress(ctx, c, false); err != nil {
			t.Error(err)
		}
		var pods harness.List[harness.Pod]
		if err := env.Get(ctx, &pods, "-n", c.Namespace, "pods", "-l", "app.kubernetes.io/instance=ectobase"); err != nil {
			t.Fatal(err)
		}
		if len(pods.Items) == 0 {
			t.Fatalf("%s's namespace %s has no ectobase pods", c.Name, c.Namespace)
		}
		for _, p := range pods.Items {
			if p.Metadata.Labels["app.kubernetes.io/component"] == "cell-agent" {
				continue
			}
			if p.Spec.AutomountServiceAccountToken == nil || *p.Spec.AutomountServiceAccountToken {
				t.Errorf("the pod %s/%s of %s may mount a ServiceAccount token (automountServiceAccountToken %v)", c.Namespace, p.Metadata.Name, c.Name, p.Spec.AutomountServiceAccountToken)
			}
		}
	}
}
