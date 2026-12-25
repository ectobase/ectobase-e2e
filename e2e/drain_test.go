// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

//go:build e2e

package e2e

import (
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ectobase/ectobase-e2e/internal/harness"
)

// vmC is the Machine the drain moves: its interface is of the pinned
// network class, so it cannot migrate live.
const vmC = "vm-c"

// machineUIDLabel labels every runtime object of a Machine with its UID,
// in central and in the cells.
const machineUIDLabel = "runtime.ectobase.dev/machine-uid"

// testDrainOffline (spec §8.4): a host drain moves a Machine that cannot
// migrate live offline, and its cell does that by itself. First vm-a moves offline
// onto vm-b's host (colocate), so that vm-a and vm-b share one cell-a host and the
// other is empty. vm-c, whose interface is of the class evpn-pinned
// (liveMigration: false), runs alone on the empty host and writes its data area. That
// host's spec.drain is set in cell-a: the cell's mode table refuses Live (the grant's
// pinned policy, and no provider qualified for live migration) and goes Offline, which
// its log says. vm-c runs at the cell's next epoch on the other cell-a host with its
// IP, MAC and data, and booted anew; central's assignment stayed as it was; the old
// epoch left no Fence, since its host let go; the grants of the new run still pin
// liveMigration false; the host reports Drained=True. The host is then undrained and
// vm-c deleted with everything it held, so that the later scenarios find vm-a and vm-b
// together on one host. From vm-a's move to vm-c's deletion no client is put on Ceph's
// blocklist.
func testDrainOffline(t *testing.T) {
	before, moved := osdMapNow(t), machine(t, vmA)
	colocate(t)
	a, b := machine(t, vmA), machine(t, vmB)
	shared := a.Status.Host
	if b.Status.Host != shared {
		t.Fatalf("vm-a runs on %s and vm-b on %s; colocate put them together", shared, b.Status.Host)
	}
	if a.Status.Epoch != moved.Status.Epoch {
		nothingFenced(t, before, vmA, "vm-a's offline move")
	}
	drained := otherCellAHost(t, shared)
	hostIsEmpty(t, drained)
	usersBefore, err := ectoUsers()
	if err != nil {
		t.Fatal(err)
	}

	apply(t, volumeYAML(vmC))
	waitVolume(t, vmC+"-root")
	apply(t, machineYAMLWith(vmC, harness.PinnedNetworkClass))
	c := waitMachine(t, vmC, 10*time.Minute, "vm-c to run on cell-a", running(cellHosts(t, "cell-a")...))
	if c.Status.Host != drained {
		// The drain is to find it alone on its host.
		t.Logf("vm-c landed on %s, with vm-a and vm-b; moving it offline to %s", c.Status.Host, drained)
		c = moveWithin(t, vmC)
	}
	old := guest(t, vmC)
	ip, mac := address(t, old)
	lease := leaseOf(t, c.Metadata.UID)
	if lease.Spec.IP != ip || !strings.EqualFold(lease.Spec.MAC, mac) {
		t.Fatalf("vm-c has %s and %s; its NetworkLease holds %s and %s", ip, mac, lease.Spec.IP, lease.Spec.MAC)
	}
	if ip == s.ipA || ip == s.ipB {
		t.Fatalf("vm-c has %s, which vm-a (%s) or vm-b (%s) has", ip, s.ipA, s.ipB)
	}
	pinnedGrant(t, c, old)
	gB := guest(t, vmB)
	ping(t, gB, ip)
	hash, boot := writeData(t, old), bootID(t, old)
	t.Logf("vm-c runs alone on %s at epoch %d with %s (%s)", drained, old.Epoch, ip, mac)

	rec := &drainRecord{Host: drained, Target: shared, SourceEpoch: old.Epoch, MigratedSeconds: -1, DrainedSeconds: -1}
	t.Cleanup(func() { record(t, "drain-offline.json", rec) })
	start := time.Now()
	undrain := drainHost(t, drained)
	m := waitNextRun(t, c, shared)
	rec.MigratedSeconds = time.Since(start).Seconds()
	rec.Epoch = m.Status.ExecutionEpoch
	if m.Status.DelegatedUpToEpoch != c.Status.DelegatedUpToEpoch {
		t.Errorf("vm-c's cell had the epochs up to %d, and now up to %d", c.Status.DelegatedUpToEpoch, m.Status.DelegatedUpToEpoch)
	}
	// Central shows no attempt, as it made none: only the cell knows why the guest
	// could not keep its memory. Live is refused for every term that fails: the pinned
	// class, and the providers that are not qualified for live migration.
	refusal := fmt.Sprintf("network attachment %s is of network class %s, which does not allow live migration", grantName(vmC, c.Status.Epoch), harness.PinnedNetworkClass)
	eventually(t, time.Minute, "cell-a to say why it moved vm-c offline", func() (bool, string, error) {
		rec.Log = grep(podLog(t, harness.CellA.Namespace, "cell-controller-manager", "", start), "moving off a drained host")
		return slices.ContainsFunc(rec.Log, func(l string) bool { return strings.Contains(l, "live refused: ") && strings.Contains(l, refusal) }),
			fmt.Sprintf("want %q in %q", refusal, rec.Log), nil
	})
	nothingFenced(t, before, vmC, "the drain")

	g := guest(t, vmC)
	if g.Node != shared {
		t.Fatalf("vm-c's instance runs on %s, want %s", g.Node, shared)
	}
	if id := bootID(t, g); id == boot {
		t.Errorf("vm-c kept its boot id %s: it moved live", boot)
	}
	if gotIP, gotMAC := address(t, g); gotIP != ip || gotMAC != mac {
		t.Errorf("after the drain vm-c has %s and %s, want %s and %s", gotIP, gotMAC, ip, mac)
	}
	if got := readData(t, g); got != hash {
		t.Errorf("after the drain vm-c's data area hashes to %s, want %s", got, hash)
	}
	ping(t, gB, ip)
	pinnedGrant(t, m, g)
	instanceGone(t, drained, old.ID, 5*time.Minute)
	hostIsEmpty(t, drained)
	eventually(t, 10*time.Minute, "the Host "+drained+" to be Drained", func() (bool, string, error) {
		var h harness.Host
		if err := env.CellGet(ctx, harness.CellA, &h, harness.ResHost, drained); err != nil {
			return false, "", err
		}
		return h.Spec.Drain && harness.IsTrue(h.Status.Conditions, "Drained"), fmt.Sprintf("spec.drain %v, %+v", h.Spec.Drain, h.Status.Conditions), nil
	})
	rec.DrainedSeconds = time.Since(start).Seconds()

	undrain()
	eventually(t, 5*time.Minute, "the Host "+drained+" to be undrained", func() (bool, string, error) {
		var h harness.Host
		if err := env.CellGet(ctx, harness.CellA, &h, harness.ResHost, drained); err != nil {
			return false, "", err
		}
		return !h.Spec.Drain && harness.ConditionOf(h.Status.Conditions, "Drained") == nil, fmt.Sprintf("spec.drain %v, %+v", h.Spec.Drain, h.Status.Conditions), nil
	})

	// vm-c goes with everything it held.
	kubectl(t, "-n", ns, "delete", harness.ResMachine, vmC, "--wait=false")
	eventually(t, 10*time.Minute, "vm-c and its runtime objects to be gone", func() (bool, string, error) {
		left, err := heldBy(m.Metadata.UID)
		return err == nil && len(left) == 0, fmt.Sprint(left), err
	})
	instanceGone(t, shared, g.ID, 5*time.Minute)
	deleteVolume(t, vmC+"-root")
	waitMappings(t, 2)
	waitMappingsOn(t, shared, 2)
	eventually(t, 5*time.Minute, "vm-c's NetworkLease to be gone", func() (bool, string, error) {
		var leases harness.List[harness.NetworkLease]
		if err := env.Get(ctx, &leases, "-n", ns, harness.ResNetworkLease); err != nil {
			return false, "", err
		}
		n := 0
		for _, l := range leases.Items {
			if l.Spec.MachineID == m.Metadata.UID {
				n++
			}
		}
		return n == 0, fmt.Sprintf("%d of %d leases", n, len(leases.Items)), nil
	})
	eventually(t, 5*time.Minute, "Ceph's client.ecto* users to be those before vm-c", func() (bool, string, error) {
		users, err := ectoUsers()
		if err != nil {
			return false, "", err
		}
		slices.Sort(users)
		before := slices.Sorted(slices.Values(usersBefore))
		return slices.Equal(users, before), fmt.Sprintf("now %v, before %v", users, before), nil
	})
	nothingFenced(t, before, vmC, "vm-c's deletion")
}

// drainRecord is artifacts/record/drain-offline.json: what the drain of
// vm-c's host did. Durations are seconds after spec.drain was set; -1
// means it did not happen.
type drainRecord struct {
	Host        string `json:"host"`
	Target      string `json:"target"`
	SourceEpoch int64  `json:"sourceEpoch"`
	Epoch       int64  `json:"epoch"`
	// Log is what cell-a's controller manager said of the move.
	Log             []string `json:"log"`
	MigratedSeconds float64  `json:"migratedSeconds"`
	DrainedSeconds  float64  `json:"drainedSeconds"`
}

// setDrain sets or clears Host host's spec.drain in its cell.
func setDrain(host string, drain bool) (string, error) {
	c := harness.CellOf(host)
	if c == nil {
		return "", fmt.Errorf("%q is no cell's host", host)
	}
	return env.CellKubectl(ctx, c, "patch", harness.ResHost, host, "--type", "merge",
		"-p", fmt.Sprintf(`{"spec":{"drain":%v}}`, drain))
}

// drainHost drains Host host, which its cell then moves every Machine off, and returns
// what undrains it. The test's end does so too: the scenarios need all hosts.
func drainHost(t *testing.T, host string) (undrain func()) {
	t.Helper()
	undrain = sync.OnceFunc(func() {
		if out, err := setDrain(host, false); err != nil {
			t.Errorf("undraining %s: %v\n%s", host, err, out)
		}
	})
	t.Cleanup(undrain)
	if out, err := setDrain(host, true); err != nil {
		t.Fatalf("draining %s: %v\n%s", host, err, out)
	}
	return undrain
}

// netGrant is a runtime.ectobase.dev NetworkAttachment, as far as the
// suite reads it.
type netGrant struct {
	Metadata harness.Meta `json:"metadata"`
	Spec     struct {
		ClassName     string `json:"className"`
		LiveMigration bool   `json:"liveMigration"`
	} `json:"spec"`
}

// grantName is the name of the network grant (NetworkAttachment) that Machine machine
// has in central for its assignment of epoch.
func grantName(machine string, epoch int64) string {
	return fmt.Sprintf("%s.e%d.%s", machine, epoch, iface)
}

// pinnedGrant checks the network grants of Machine m and its run g: central's, the
// cell's copy of that and the run's own are of the pinned class and pin liveMigration
// false. It waits for the copy (a new assignment's may still be on its way).
func pinnedGrant(t *testing.T, m harness.Machine, g harness.Guest) {
	t.Helper()
	name := grantName(m.Metadata.Name, m.Status.Epoch)
	var base, own netGrant
	if err := env.Get(ctx, &base, "-n", ns, harness.ResNetworkAttachment, name); err != nil {
		t.Fatal(err)
	}
	var copies harness.List[netGrant]
	eventually(t, 2*time.Minute, fmt.Sprintf("the copy of the grant %s in %s", name, g.Cell), func() (bool, string, error) {
		err := env.CellGet(ctx, g.Cell, &copies, "-n", ns, harness.ResNetworkAttachment, "-l", "runtime.ectobase.dev/central-uid="+base.Metadata.UID)
		return err == nil && len(copies.Items) == 1, fmt.Sprintf("%+v", copies.Items), err
	})
	if err := env.CellGet(ctx, g.Cell, &own, "-n", ns, harness.ResNetworkAttachment, g.Run+"."+iface); err != nil {
		t.Fatal(err)
	}
	for _, p := range []netGrant{base, copies.Items[0], own} {
		if p.Spec.ClassName != harness.PinnedNetworkClass || p.Spec.LiveMigration {
			t.Errorf("the grant %s (%s) is of class %q with liveMigration %v, want %q and false", p.Metadata.Name, p.Metadata.UID, p.Spec.ClassName, p.Spec.LiveMigration, harness.PinnedNetworkClass)
		}
	}
}

// heldBy lists what is left of the Machine with uid in central
// and every cell: the Machine itself (central), and its instances, grants
// and Fences.
func heldBy(uid string) ([]string, error) {
	var left []string
	var ms harness.List[harness.Machine]
	if err := env.Get(ctx, &ms, "-n", ns, harness.ResMachine); err != nil {
		return nil, err
	}
	for _, m := range ms.Items {
		if m.Metadata.UID == uid {
			left = append(left, "machine "+m.Metadata.Name)
		}
	}
	for _, c := range harness.RuntimeScopes() {
		for _, res := range []string{harness.ResMachineInstance, harness.ResNetworkAttachment, harness.ResVolumeAttachment, harness.ResFence} {
			out, err := env.RuntimeKubectl(ctx, c, "-n", ns, "get", res, "-l", machineUIDLabel+"="+uid, "-o", "name")
			if err != nil {
				return nil, err
			}
			for _, n := range strings.Fields(out) {
				left = append(left, c.String()+" "+n)
			}
		}
	}
	return left, nil
}
