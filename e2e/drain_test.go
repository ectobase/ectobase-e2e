// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

//go:build e2e

package e2e

import (
	"fmt"
	"maps"
	"slices"
	"strings"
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
// migrate live offline. First vm-a moves offline onto vm-b's host
// (colocate), so that vm-a and vm-b share one cell-a host and the other
// is empty. vm-c, whose interface is of the class evpn-pinned
// (liveMigration: false), runs alone on the empty host and writes its
// data area. That host's spec.drain is set in cell-a: the hostwatch asks
// for vm-c's migration (Auto), core's mode table refuses Live (the
// grant's pinned policy, and no provider qualified for live migration)
// and goes Offline. vm-c runs at the next epoch on the other cell-a host
// with its IP, MAC and data; the old epoch is fenced (Migration); no
// attempt ran live; the grant at the new epoch still pins liveMigration
// false; the host reports Drained=True. The host is then undrained and
// vm-c deleted with everything it held, so that the later scenarios find
// vm-a and vm-b together on one host.
func testDrainOffline(t *testing.T) {
	colocate(t)
	a, b := machine(t, vmA), machine(t, vmB)
	shared := a.Status.Host
	if b.Status.Host != shared {
		t.Fatalf("vm-a runs on %s and vm-b on %s; colocate put them together", shared, b.Status.Host)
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
		// The pinned class keeps it from moving live; only the drain is
		// to find it alone on its host.
		t.Logf("vm-c landed on %s, with vm-a and vm-b; moving it offline to %s", c.Status.Host, drained)
		requestMigration(t, vmC, c.Status.Epoch, "Offline", drained, "")
		c = waitMigrated(t, vmC, c.Status.Epoch, drained)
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
	pinnedGrant(t, c)
	gB := guest(t, vmB)
	ping(t, gB, ip)
	hash := writeData(t, old)
	t.Logf("vm-c runs alone on %s at epoch %d with %s (%s)", drained, c.Status.Epoch, ip, mac)

	rec := &drainRecord{Host: drained, Target: shared, SourceEpoch: c.Status.Epoch, MigratedSeconds: -1, DrainedSeconds: -1}
	t.Cleanup(func() { record(t, "drain-offline.json", rec) })
	t.Cleanup(func() {
		// Undrained however the scenario ends: a draining host binds
		// nothing, and the later scenarios need both cell-a hosts.
		if _, err := setDrain(drained, false); err != nil {
			t.Errorf("undraining %s: %v", drained, err)
		}
	})
	start := time.Now()
	if out, err := setDrain(drained, true); err != nil {
		t.Fatalf("draining %s: %v\n%s", drained, err, out)
	}
	seen, reasons := map[string]bool{}, map[string]bool{}
	m := waitMachine(t, vmC, 15*time.Minute, fmt.Sprintf("vm-c to move off the drained %s to %s", drained, shared), func(m harness.Machine) (bool, error) {
		st := m.Status.Migration
		active := st != nil && st.Phase != ""
		if active {
			seen[st.Trigger+"/"+st.Mode] = true
			if st.Mode != "Offline" {
				return false, fmt.Errorf("the drain started a %s attempt (%s); vm-c's network class pins live migration off", st.Mode, st.Trigger)
			}
			reasons[st.OfflineReason] = true
			if !strings.HasPrefix(st.OfflineReason, "live refused:") {
				return false, fmt.Errorf("vm-c's %s/%s attempt has the offlineReason %q, want one starting %q", st.Trigger, st.Mode, st.OfflineReason, "live refused:")
			}
		}
		cond := harness.ConditionOf(m.Status.Conditions, "Migration")
		if cond != nil && !active && m.Status.Epoch == c.Status.Epoch && (cond.Reason == "RolledBack" || cond.Reason == "Blocked") {
			return false, fmt.Errorf("the migration %s: %s", cond.Reason, cond.Message)
		}
		ok, _ := running(shared)(m)
		return ok && !active && m.Status.Epoch > c.Status.Epoch && cond != nil && cond.Status == "True" && cond.Reason == "Succeeded", nil
	})
	rec.MigratedSeconds = time.Since(start).Seconds()
	rec.Epoch = m.Status.Epoch
	rec.Attempts = slices.Sorted(maps.Keys(seen))
	rec.OfflineReasons = slices.Sorted(maps.Keys(reasons))
	cond := harness.ConditionOf(m.Status.Conditions, "Migration")
	rec.Message = cond.Message
	if m.Status.Epoch != c.Status.Epoch+1 {
		t.Errorf("vm-c went from epoch %d to %d; an offline migration takes one", c.Status.Epoch, m.Status.Epoch)
	}
	refusal := fmt.Sprintf("network attachment %s is of network class %s, which does not allow live migration", grantName(vmC, c.Status.Epoch), harness.PinnedNetworkClass)
	// Live is refused for every term that fails: the pinned class, and the
	// providers that are not qualified for live migration.
	prefix, suffix := "offline (live refused: ", fmt.Sprintf("): the Machine runs at epoch %d", m.Status.Epoch)
	if !strings.HasPrefix(cond.Message, prefix) || !strings.HasSuffix(cond.Message, suffix) || !strings.Contains(cond.Message, refusal) {
		t.Errorf("vm-c's Migration condition says %q, want %q…%q naming %q", cond.Message, prefix, suffix, refusal)
	}
	if st := m.Status.Migration; st == nil || st.SourceEpoch != c.Status.Epoch || st.LiveAttempts != 0 || st.OfflineReason != "" {
		t.Errorf("vm-c's ended migration %+v; want it from epoch %d with no live attempt and no offlineReason", st, c.Status.Epoch)
	} else {
		rec.LiveAttempts = st.LiveAttempts
	}
	if len(seen) > 0 && !seen["Drain/Offline"] {
		t.Errorf("vm-c's attempts were %v; the drain's is Drain/Offline", rec.Attempts)
	}
	waitEpochFence(t, fmt.Sprintf("%s.e%d", vmC, c.Status.Epoch), "Migration")

	g := guest(t, vmC)
	if g.Node != shared {
		t.Fatalf("vm-c's instance runs on %s, want %s", g.Node, shared)
	}
	if gotIP, gotMAC := address(t, g); gotIP != ip || gotMAC != mac {
		t.Errorf("after the drain vm-c has %s and %s, want %s and %s", gotIP, gotMAC, ip, mac)
	}
	if got := readData(t, g); got != hash {
		t.Errorf("after the drain vm-c's data area hashes to %s, want %s", got, hash)
	}
	ping(t, gB, ip)
	pinnedGrant(t, m)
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

	if out, err := setDrain(drained, false); err != nil {
		t.Fatalf("undraining %s: %v\n%s", drained, err, out)
	}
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
		left, err := heldBy(vmC, m.Metadata.UID)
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
}

// drainRecord is artifacts/record/drain-offline.json: what the drain of
// vm-c's host did. Durations are seconds after spec.drain was set; -1
// means it did not happen.
type drainRecord struct {
	Host        string `json:"host"`
	Target      string `json:"target"`
	SourceEpoch int64  `json:"sourceEpoch"`
	Epoch       int64  `json:"epoch"`
	// Attempts are the trigger/mode pairs of the attempts seen in progress.
	Attempts []string `json:"attempts"`
	// OfflineReasons are the offlineReasons of the attempts seen in
	// progress.
	OfflineReasons  []string `json:"offlineReasons"`
	LiveAttempts    int32    `json:"liveAttempts"`
	Message         string   `json:"message"`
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

// netGrant is a runtime.ectobase.dev NetworkAttachment, as far as the
// suite reads it.
type netGrant struct {
	Metadata harness.Meta `json:"metadata"`
	Spec     struct {
		ClassName     string `json:"className"`
		LiveMigration bool   `json:"liveMigration"`
	} `json:"spec"`
}

// grantName is the name of Machine machine's network grant (its
// NetworkAttachment) at epoch.
func grantName(machine string, epoch int64) string {
	return fmt.Sprintf("%s.e%d.%s", machine, epoch, iface)
}

// pinnedGrant checks Machine m's network grant at its epoch, in central and
// in its cell: of the pinned class, and pinning liveMigration false. It
// waits for the cell's copy (a new epoch's may still be on its way).
func pinnedGrant(t *testing.T, m harness.Machine) {
	t.Helper()
	name := grantName(m.Metadata.Name, m.Status.Epoch)
	var g netGrant
	if err := env.Get(ctx, &g, "-n", ns, harness.ResNetworkAttachment, name); err != nil {
		t.Fatal(err)
	}
	if g.Spec.ClassName != harness.PinnedNetworkClass || g.Spec.LiveMigration {
		t.Errorf("the grant %s is of class %q with liveMigration %v, want %q and false", name, g.Spec.ClassName, g.Spec.LiveMigration, harness.PinnedNetworkClass)
	}
	cell := cellOf(t, m.Status.Host)
	var copies harness.List[netGrant]
	eventually(t, 2*time.Minute, fmt.Sprintf("the copy of the grant %s in %s", name, cell), func() (bool, string, error) {
		err := env.CellGet(ctx, cell, &copies, "-n", ns, harness.ResNetworkAttachment, "-l", "runtime.ectobase.dev/central-uid="+g.Metadata.UID)
		return err == nil && len(copies.Items) == 1, fmt.Sprintf("%+v", copies.Items), err
	})
	if p := copies.Items[0]; p.Spec.ClassName != harness.PinnedNetworkClass || p.Spec.LiveMigration {
		t.Errorf("%s's copy of the grant %s is of class %q with liveMigration %v, want %q and false", cell, name, p.Spec.ClassName, p.Spec.LiveMigration, harness.PinnedNetworkClass)
	}
}

// waitEpochFence waits until the Fence name, of an epoch whose host is alive,
// has reason, names both providers as enforcers and no host address, and is
// Complete with both Enforced.
func waitEpochFence(t *testing.T, name, reason string) {
	t.Helper()
	eventually(t, 10*time.Minute, fmt.Sprintf("the Fence %s (%s) to be enforced", name, reason), func() (bool, string, error) {
		var f harness.Fence
		if err := env.Get(ctx, &f, "-n", ns, harness.ResFence, name); err != nil {
			return false, "", err
		}
		ok := f.Spec.Reason == reason && len(f.Spec.HostAddresses) == 0 &&
			slices.Contains(f.Spec.Enforcers, harness.NetworkPlugin) && slices.Contains(f.Spec.Enforcers, "volumepool/"+harness.VolumePool) &&
			f.Enforced() && harness.IsTrue(f.Status.Conditions, "Complete")
		return ok, fmt.Sprintf("spec %+v status %+v", f.Spec, f.Status), nil
	})
}

// heldBy lists what is left of the Machine name with uid in central
// and every cell: the Machine itself (central), and its instances, grants
// and Fences.
func heldBy(name, uid string) ([]string, error) {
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
		for _, res := range []string{harness.ResMachineInstance, harness.ResNetworkAttachment, harness.ResVolumeAttachment} {
			out, err := env.RuntimeKubectl(ctx, c, "-n", ns, "get", res, "-l", machineUIDLabel+"="+uid, "-o", "name")
			if err != nil {
				return nil, err
			}
			for _, n := range strings.Fields(out) {
				left = append(left, c.String()+" "+n)
			}
		}
	}
	var fs harness.List[harness.Object]
	if err := env.Get(ctx, &fs, "-n", ns, harness.ResFence); err != nil {
		return nil, err
	}
	for _, f := range fs.Items {
		if strings.HasPrefix(f.Metadata.Name, name+".e") {
			left = append(left, "fence "+f.Metadata.Name)
		}
	}
	return left, nil
}
