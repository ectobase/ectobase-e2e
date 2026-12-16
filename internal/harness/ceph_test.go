// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package harness

import "testing"

func TestCephIP(t *testing.T) {
	for subnet, want := range map[string]string{
		"172.18.0.0/16": "172.18.255.200",
		"10.1.2.0/24":   "10.1.2.200",
	} {
		if got, err := CephIP(subnet); err != nil || got != want {
			t.Errorf("CephIP(%s) = %q, %v; want %q", subnet, got, err, want)
		}
	}
	for _, bad := range []string{"10.1.2.0/25", "fc00::/64", "garbage"} {
		if got, err := CephIP(bad); err == nil {
			t.Errorf("CephIP(%s) = %q; want an error", bad, got)
		}
	}
}
