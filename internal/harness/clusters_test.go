// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package harness

import (
	"reflect"
	"testing"
)

func TestIPv4Subnet(t *testing.T) {
	got, err := IPv4Subnet("fc00:f853:ccd:e793::/64 172.18.0.0/16 ")
	if err != nil || got != "172.18.0.0/16" {
		t.Errorf("IPv4Subnet = %q, %v; want 172.18.0.0/16", got, err)
	}
	if _, err := IPv4Subnet("fc00:f853:ccd:e793::/64"); err == nil {
		t.Error("IPv4Subnet of an IPv6-only network succeeded")
	}
}

// The kind network's subnet must leave room for the Ceph container's
// fixed address, checked before anything is made in it.
func TestKindSubnet(t *testing.T) {
	if got, err := kindSubnet("172.18.0.0/16 fc00:f853:ccd:e793::/64"); err != nil || got != "172.18.0.0/16" {
		t.Errorf("kindSubnet = %q, %v; want 172.18.0.0/16", got, err)
	}
	for _, bad := range []string{"172.18.0.0/24 fc00::/64", "fc00::/64"} {
		if got, err := kindSubnet(bad); err == nil {
			t.Errorf("kindSubnet(%q) = %q; want an error", bad, got)
		}
	}
}

func TestSysRemountArgs(t *testing.T) {
	want := []string{"exec", "ectobase-e2e-worker2", "mount", "-o", "remount,rw", "/sys"}
	if got := sysRemountArgs("ectobase-e2e-worker2"); !reflect.DeepEqual(got, want) {
		t.Errorf("sysRemountArgs = %v, want %v", got, want)
	}
}

// Central's external endpoint is labelled (Down removes it), answers at
// central.e2e on the kind network, and relays to the control plane's
// kube-apiserver.
func TestCentralEndpointArgs(t *testing.T) {
	want := []string{"run", "-d", "--name", "ectobase-e2e-central", "--label", "dev.ectobase.e2e=1",
		"--network", "kind", "--network-alias", "central.e2e", "hostkit:x",
		"-c", "exec busybox tcpsvd -c 200 0.0.0.0 6443 busybox nc 172.18.0.2 6443"}
	if got := centralEndpointArgs("hostkit:x", "172.18.0.2"); !reflect.DeepEqual(got, want) {
		t.Errorf("centralEndpointArgs = %v, want %v", got, want)
	}
	if CentralServer != "https://central.e2e:6443" {
		t.Errorf("CentralServer = %s", CentralServer)
	}
}

// The endpoint comes back at the address the cells' egress policies allow,
// and under its alias: it is reattached at both before it starts.
func TestRestartCentralEndpointArgs(t *testing.T) {
	want := [][]string{
		{"network", "disconnect", "kind", "ectobase-e2e-central"},
		{"network", "connect", "--ip", "172.18.0.9", "--alias", "central.e2e", "kind", "ectobase-e2e-central"},
		{"start", "ectobase-e2e-central"},
	}
	if got := restartCentralEndpointArgs("172.18.0.9"); !reflect.DeepEqual(got, want) {
		t.Errorf("restartCentralEndpointArgs = %v, want %v", got, want)
	}
}
