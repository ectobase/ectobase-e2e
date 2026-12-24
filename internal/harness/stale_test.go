// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package harness

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestStaleClusters(t *testing.T) {
	out := "ectobase-central\nkind\nectobase-smoke\nother-ectobase\n"
	if got, want := StaleClusters(out), []string{"ectobase-central", "ectobase-smoke"}; !slices.Equal(got, want) {
		t.Errorf("StaleClusters = %v, want %v", got, want)
	}
	if got := StaleClusters(""); len(got) != 0 {
		t.Errorf("StaleClusters(\"\") = %v, want none", got)
	}
}

func TestIsEctobaseLink(t *testing.T) {
	for name, want := range map[string]bool{
		"br-10000":         true,
		"vx-10000":         true,
		"ecto0123456789a":  true,
		"ebt0123456789ab":  true,
		"ebt0123456789a":   false, // eleven hex digits
		"br0":              false, // the operator's bridge
		"br-6669384359b5":  false, // Docker's network bridge
		"br-123456789012":  false, // Docker's, all digits
		"ecto0123":         false,
		"eth0":             false,
		"vxlan.calico":     false,
		"br-100000":        false, // six digits: no VNI of the agent
		"vx-100000":        false,
		"ecto0123456789ab": false, // twelve hex digits
		"ecto0123456789A":  false, // upper case
	} {
		if got := IsEctobaseLink(name); got != want {
			t.Errorf("IsEctobaseLink(%q) = %v, want %v", name, got, want)
		}
		if got := IsEctobaseTap(name); got != (want && strings.HasPrefix(name, "e")) {
			t.Errorf("IsEctobaseTap(%q) = %v", name, got)
		}
	}
}

func TestParseLinkNames(t *testing.T) {
	out := `1: lo: <LOOPBACK,UP,LOWER_UP> mtu 65536 qdisc noqueue state UNKNOWN mode DEFAULT group default qlen 1000\    link/loopback 00:00:00:00:00:00 brd 00:00:00:00:00:00
2: eth0@if9: <BROADCAST,MULTICAST,UP,LOWER_UP> mtu 1500 qdisc noqueue state UP mode DEFAULT group default \    link/ether 02:42:ac:12:00:03 brd ff:ff:ff:ff:ff:ff link-netnsid 0
5: br-10000: <BROADCAST,MULTICAST,UP,LOWER_UP> mtu 1450 qdisc noqueue state UP mode DEFAULT group default qlen 1000\    link/ether aa:bb:cc:dd:ee:ff brd ff:ff:ff:ff:ff:ff
6: vx-10000: <BROADCAST,MULTICAST,UP,LOWER_UP> mtu 1450 qdisc noqueue master br-10000 state UNKNOWN mode DEFAULT group default qlen 1000\    link/ether aa:bb:cc:dd:ee:fe brd ff:ff:ff:ff:ff:ff
7: ecto0123456789a: <BROADCAST,MULTICAST,UP,LOWER_UP> mtu 1450 qdisc mq master br-10000 state UP mode DEFAULT group default qlen 1000\    link/ether 52:54:00:00:00:01 brd ff:ff:ff:ff:ff:ff
`
	want := []string{"lo", "eth0", "br-10000", "vx-10000", "ecto0123456789a"}
	if got := ParseLinkNames(out); !slices.Equal(got, want) {
		t.Errorf("ParseLinkNames = %v, want %v", got, want)
	}
}

func TestHostLinks(t *testing.T) {
	sysfs := t.TempDir()
	for _, n := range []string{"lo", "br-6669384359b5", "vx-10001", "ecto00000000abc"} {
		if err := os.MkdirAll(filepath.Join(sysfs, "class", "net", n), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	got, err := HostLinks(sysfs)
	if want := []string{"ecto00000000abc", "vx-10001"}; err != nil || !slices.Equal(got, want) {
		t.Errorf("HostLinks = %v, %v; want %v", got, err, want)
	}
}

func TestListRBDMappings(t *testing.T) {
	sysfs := t.TempDir()
	if got, err := ListRBDMappings(sysfs); err != nil || len(got) != 0 {
		t.Fatalf("without rbd loaded: %v, %v; want none", got, err)
	}
	write := func(id, pool, ns, image string) {
		dir := filepath.Join(sysfs, "bus", "rbd", "devices", id)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		for attr, v := range map[string]string{"pool": pool, "pool_ns": ns, "name": image, "client_id": "client4" + id, "client_addr": "172.18.0.4:0/31788866" + id} {
			if err := os.WriteFile(filepath.Join(dir, attr), []byte(v+"\n"), 0o444); err != nil {
				t.Fatal(err)
			}
		}
	}
	write("10", "ectobase", "v-abc", "img")
	write("2", "rbd", "", "other")
	got, err := ListRBDMappings(sysfs)
	if err != nil || len(got) != 2 || got[0].ID != "2" || got[1].ID != "10" {
		t.Fatalf("ListRBDMappings = %+v, %v; want ids 2 and 10, in order", got, err)
	}
	if got[1] != (RBDMapping{ID: "10", Pool: "ectobase", Namespace: "v-abc", Image: "img", ClientID: "client410", ClientAddr: "172.18.0.4:0/3178886610"}) {
		t.Errorf("mapping 10 = %+v", got[1])
	}
	suite := SuiteMappings(got)
	if len(suite) != 1 || suite[0].ID != "10" {
		t.Errorf("SuiteMappings = %+v, want only id 10 (pool %s)", suite, CephPool)
	}
}

func TestRBDMappingBlockEntry(t *testing.T) {
	for addr, want := range map[string]string{
		"240.18.0.4:0/3178886688":         "240.18.0.4:0/0",
		"[100::4]:0/3178886688":           "[100::4]:0/0",
		"(unrecognized address family 0)": "",
		"":                                "",
	} {
		if got := (RBDMapping{ClientAddr: addr}).BlockEntry(); got != want {
			t.Errorf("BlockEntry of %q = %q, want %q", addr, got, want)
		}
	}
}
