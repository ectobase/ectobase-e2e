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

func TestTaintAlreadyGone(t *testing.T) {
	for stderr, want := range map[string]bool{
		`error: taint "node-role.kubernetes.io/control-plane:NoSchedule" not found`:      true,
		`error: taint "node-role.kubernetes.io/control-plane" not found`:                 true,
		`Error from server (NotFound): nodes "ectobase-central-control-plane" not found`: false,
		`error: taint "other" not found`:                                                 false,
		``:                                                                               false,
	} {
		if got := taintAlreadyGone(stderr); got != want {
			t.Errorf("taintAlreadyGone(%q) = %v, want %v", stderr, got, want)
		}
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
	want := []string{"exec", "ectobase-pool-a-worker", "mount", "-o", "remount,rw", "/sys"}
	if got := sysRemountArgs("ectobase-pool-a-worker"); !reflect.DeepEqual(got, want) {
		t.Errorf("sysRemountArgs = %v, want %v", got, want)
	}
}
