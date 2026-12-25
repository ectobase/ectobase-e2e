// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

//go:build e2e

package e2e

import (
	"bytes"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/ectobase/ectobase-e2e/internal/harness"
)

// testGoldenPath (spec §4.1): the tenant makes an evpn Network and two Ceph
// Volumes imported from the guest artifact (with its pull Secret), then
// vm-a, which runs on a cell-a host with the DHCP address its NetworkLease
// holds, and which its cell has (isDelegatedTo); vm-b runs on the other cell-a host,
// moved there if need be, and pings vm-a; data written
// to vm-a's disk survives a power-off and power-on (a new boot id proves
// that the guest rebooted). Last, each host's certificate reads its own
// VM's grants in the cell and not the other host's, and vm-a's
// volume grant is authorized for vm-a's host (authorizedFor).
func testGoldenPath(t *testing.T) {
	apply(t, networkYAML())
	eventually(t, 3*time.Minute, "the Network to be Ready", func() (bool, string, error) {
		var n harness.Network
		if err := env.Get(ctx, &n, "-n", ns, harness.ResNetwork, network); err != nil {
			return false, "", err
		}
		return harness.IsTrue(n.Status.Conditions, "Ready"), fmt.Sprintf("%+v", n.Status), nil
	})

	apply(t, volumeYAML(vmA)+"---\n"+volumeYAML(vmB))
	for _, v := range []string{vmA + "-root", vmB + "-root"} {
		eventually(t, 10*time.Minute, "the Volume "+v+" to be imported", func() (bool, string, error) {
			var vol harness.Volume
			if err := env.Get(ctx, &vol, "-n", ns, harness.ResVolume, v); err != nil {
				return false, "", err
			}
			if vol.Status.Phase == "Failed" {
				t.Fatalf("the Volume %s failed: %+v", v, vol.Status.Conditions)
			}
			return vol.Status.Phase == "Available", fmt.Sprintf("%+v", vol.Status), nil
		})
	}

	apply(t, machineYAML(vmA))
	a := waitMachine(t, vmA, 10*time.Minute, "vm-a to run on cell-a", running(cellHosts(t, "cell-a")...))
	isDelegatedTo(t, vmA, harness.CellA)
	gA := guest(t, vmA)
	s.ipA, s.macA = address(t, gA)
	lease := leaseOf(t, a.Metadata.UID)
	if lease.Spec.IP != s.ipA || !strings.EqualFold(lease.Spec.MAC, s.macA) {
		t.Fatalf("vm-a has %s and %s; its NetworkLease holds %s and %s", s.ipA, s.macA, lease.Spec.IP, lease.Spec.MAC)
	}
	t.Logf("vm-a runs on %s at epoch %d of %d to %d with %s (%s)", a.Status.Host, a.Status.ExecutionEpoch, a.Status.Epoch, a.Status.DelegatedUpToEpoch, s.ipA, s.macA)

	apply(t, machineYAML(vmB))
	b := waitMachine(t, vmB, 10*time.Minute, "vm-b to run on cell-a", running(cellHosts(t, "cell-a")...))
	if b.Status.Host == a.Status.Host {
		t.Logf("vm-b landed on vm-a's host %s; moving it to %s", b.Status.Host, otherCellAHost(t, a.Status.Host))
		b = moveWithin(t, vmB)
	}
	gB := guest(t, vmB)
	s.ipB, _ = address(t, gB)
	if s.ipB == s.ipA {
		t.Fatalf("vm-a and vm-b share %s", s.ipA)
	}
	t.Logf("vm-b runs on %s with %s", b.Status.Host, s.ipB)
	ping(t, gB, s.ipA)

	boot := bootID(t, gA)
	s.dataHash = writeData(t, gA)
	setPower(t, vmA, "Off")
	waitMachine(t, vmA, 5*time.Minute, "vm-a to stop", func(m harness.Machine) (bool, error) {
		return m.Status.State == "Stopped", nil
	})
	setPower(t, vmA, "On")
	waitMachine(t, vmA, 5*time.Minute, "vm-a to run again", running(a.Status.Host))
	gA = guest(t, vmA)
	if id := bootID(t, gA); id == boot {
		t.Fatalf("vm-a kept its boot id %s across the power cycle: it never rebooted", boot)
	}
	if ip, mac := address(t, gA); ip != s.ipA || mac != s.macA {
		t.Fatalf("after the power cycle vm-a has %s and %s, want %s and %s", ip, mac, s.ipA, s.macA)
	}
	if got := readData(t, gA); got != s.dataHash {
		t.Fatalf("after the power cycle vm-a's data area hashes to %s, want %s", got, s.dataHash)
	}

	authorizedFor(t, vmA, gA)

	// Both VMs run on different hosts: each host's certificate reads its
	// own VM's grants and not the other's, which it is told do not exist
	// (cell-apiserver spec §4.5, §8.3). The volume grant holds the credential of
	// its host.
	hostA, hostB := a.Status.Host, b.Status.Host
	gB = guest(t, vmB)
	grantA := harness.ResNetworkAttachment + "/" + gA.Run + "." + iface
	grantB := harness.ResNetworkAttachment + "/" + gB.Run + "." + iface
	volA := harness.ResVolumeAttachment + "/" + runGrant(t, vmA+"-root", gA).Metadata.Name
	volB := harness.ResVolumeAttachment + "/" + runGrant(t, vmB+"-root", gB).Metadata.Name
	for grant, host := range map[string]string{grantA: hostA, grantB: hostB, volA: hostA, volB: hostB} {
		eventually(t, 2*time.Minute, fmt.Sprintf("cell-a's grant %s to be labelled for %s", grant, host), func() (bool, string, error) {
			var g harness.Object
			if err := env.CellGet(ctx, harness.CellA, &g, "-n", ns, grant); err != nil {
				return false, "", err
			}
			return g.Metadata.Labels["runtime.ectobase.dev/host"] == host, fmt.Sprint(g.Metadata.Labels), nil
		})
	}
	for _, c := range []struct{ host, own, other string }{{hostA, grantA, grantB}, {hostB, grantB, grantA}, {hostA, volA, volB}, {hostB, volB, volA}} {
		if out, err := asHost(c.host, "get", "-n", ns, c.own); err != nil {
			t.Fatalf("host %s reading its own grant %s: %v\n%s", c.host, c.own, err, out)
		}
		_, err := asHost(c.host, "get", "-n", ns, c.other)
		refused(t, err, "NotFound", fmt.Sprintf("host %s reading the grant %s of another host's VM", c.host, c.other))
	}
}

// authorization is a VolumeAttachment's host authorization. It holds a
// credential: never print one.
type authorization struct {
	Status struct {
		Context     []byte `json:"context"`
		HostBinding *struct {
			Revision int64             `json:"revision"`
			HostRef  harness.ObjectRef `json:"hostRef"`
		} `json:"hostBinding"`
		Authorization *struct {
			BindingRevision int64             `json:"bindingRevision"`
			HostRef         harness.ObjectRef `json:"hostRef"`
			Credential      []byte            `json:"credential"`
		} `json:"authorization"`
		Conditions []harness.Condition `json:"conditions"`
	} `json:"status"`
}

// authorizedFor fails unless the grant that g, the run of Machine name, has of its boot
// volume is authorized for its host alone (M4 plan, host-scoped authorization): the cell
// recorded the host's incarnation as its binding, the provider answered that revision
// with Authorized=True and a credential, and the credential is in the authorization
// only, not in the grant's connection context. Central's grant, which the cell has of
// the assignment, has neither: no credential leaves the cell. The Machine shows
// VolumesAuthorized only while it is refused.
func authorizedFor(t *testing.T, name string, g harness.Guest) {
	t.Helper()
	host, uid := g.Node, hostUID(t, g.Cell, g.Node)
	grant := runGrant(t, name+"-root", g).Metadata.Name
	eventually(t, 2*time.Minute, "the grant "+grant+" to be authorized for "+host, func() (bool, string, error) {
		var a authorization
		if err := env.CellGet(ctx, g.Cell, &a, "-n", ns, harness.ResVolumeAttachment, grant); err != nil {
			return false, "", err
		}
		b, z, state := a.Status.HostBinding, a.Status.Authorization, fmt.Sprintf("%+v", a.Status.Conditions)
		switch {
		case b == nil || z == nil:
			return false, fmt.Sprintf("has a host binding: %v, an authorization: %v; %s", b != nil, z != nil, state), nil
		case b.HostRef.UID != uid || z.HostRef != b.HostRef || z.BindingRevision != b.Revision:
			return false, fmt.Sprintf("bound to %+v at revision %d, authorized for %+v at %d; %s has the UID %s; %s", b.HostRef, b.Revision, z.HostRef, z.BindingRevision, host, uid, state), nil
		case !harness.IsTrue(a.Status.Conditions, "Authorized"):
			return false, state, nil
		}
		if len(z.Credential) == 0 || len(a.Status.Context) == 0 {
			t.Fatalf("the grant %s has a credential of %d bytes and a context of %d; want both", grant, len(z.Credential), len(a.Status.Context))
		}
		if bytes.Contains(a.Status.Context, z.Credential) {
			t.Fatalf("the connection context of the grant %s holds the host's credential", grant)
		}
		return true, "", nil
	})
	var a authorization
	if err := env.Get(ctx, &a, "-n", ns, harness.ResVolumeAttachment, volumeGrant(t, name+"-root")); err != nil {
		t.Fatal(err)
	}
	if a.Status.HostBinding != nil || a.Status.Authorization != nil {
		t.Errorf("central's grant of %s-root has a host binding: %v, an authorization: %v; both are the cell's", name, a.Status.HostBinding != nil, a.Status.Authorization != nil)
	}
	if c := harness.ConditionOf(machine(t, name).Status.Conditions, "VolumesAuthorized"); c != nil && c.Status != "True" {
		t.Errorf("%s runs with VolumesAuthorized %+v", name, c)
	}
}

// volumeGrant is the name of Volume vol's one live VolumeAttachment in central: that of
// the assignment.
func volumeGrant(t *testing.T, vol string) string {
	t.Helper()
	gs, err := grantsOfVolume(central, volumeUID(t, vol))
	if err != nil {
		t.Fatal(err)
	}
	if len(gs) != 1 {
		t.Fatalf("%s has %d VolumeAttachments, want 1: %+v", vol, len(gs), gs)
	}
	return gs[0].Metadata.Name
}
