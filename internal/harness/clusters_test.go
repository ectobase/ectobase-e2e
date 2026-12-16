// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package harness

import "testing"

func TestIPv4Subnet(t *testing.T) {
	got, err := IPv4Subnet("fc00:f853:ccd:e793::/64 172.18.0.0/16 ")
	if err != nil || got != "172.18.0.0/16" {
		t.Errorf("IPv4Subnet = %q, %v; want 172.18.0.0/16", got, err)
	}
	if _, err := IPv4Subnet("fc00:f853:ccd:e793::/64"); err == nil {
		t.Error("IPv4Subnet of an IPv6-only network succeeded")
	}
}
