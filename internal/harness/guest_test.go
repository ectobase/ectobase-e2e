// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package harness

import "testing"

func TestPingCount(t *testing.T) {
	out := "PING 10.20.0.3 (10.20.0.3): 56 data bytes\n64 bytes from 10.20.0.3: seq=0 ttl=64 time=0.5 ms\n\n--- 10.20.0.3 ping statistics ---\n300 packets transmitted, 296 packets received, 1% packet loss\nround-trip min/avg/max = 0.3/0.6/9.1 ms\n"
	if tx, rx, ok := PingCount(out); !ok || tx != 300 || rx != 296 {
		t.Errorf("PingCount = %d, %d, %v; want 300, 296", tx, rx, ok)
	}
	if _, _, ok := PingCount("ping: sendto: Network unreachable\n"); ok {
		t.Error("PingCount without a summary is ok")
	}
}

func TestGuestAddress(t *testing.T) {
	out := "2: eth0    inet 10.20.0.7/24 scope global eth0\\       valid_lft forever preferred_lft forever\n52:54:00:12:34:56\n"
	ip, mac, ok := GuestAddress(out)
	if !ok || ip != "10.20.0.7" || mac != "52:54:00:12:34:56" {
		t.Errorf("GuestAddress = %q, %q, %v", ip, mac, ok)
	}
	if _, _, ok := GuestAddress("52:54:00:12:34:56\n"); ok {
		t.Error("GuestAddress without an inet line is ok")
	}
}

func TestSHA256Of(t *testing.T) {
	h := "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"
	if got, ok := SHA256Of(h + "  -\n"); !ok || got != h {
		t.Errorf("SHA256Of = %q, %v", got, ok)
	}
	if _, ok := SHA256Of("dd: /dev/vda: Input/output error\n"); ok {
		t.Error("SHA256Of an error is ok")
	}
}
