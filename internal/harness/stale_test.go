// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package harness

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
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
		"br0":              false,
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
	if got[1] != (RBDMapping{ID: "10", Pool: "ectobase", Namespace: "v-abc", Image: "img", ClientID: "client410", ClientAddr: "172.18.0.4:0/3178886610", NoDevice: true}) {
		t.Errorf("mapping 10 = %+v", got[1])
	}
	suite := SuiteMappings(got)
	if len(suite) != 1 || suite[0].ID != "10" {
		t.Errorf("SuiteMappings = %+v, want only id 10 (pool %s)", suite, CephPool)
	}
}

// A live migration's target unmaps its read-only mapping once it has the
// writable one. The block device goes first: that sample is no second writer.
func TestWritableWithoutDevice(t *testing.T) {
	sysfs := t.TempDir()
	add := func(id, client, ro string) {
		for path, content := range map[string]string{"bus/rbd/devices/" + id + "/client_id": client, "block/rbd" + id + "/ro": ro} {
			p := filepath.Join(sysfs, path)
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, []byte(content+"\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	remove := func(id string) {
		if err := os.RemoveAll(filepath.Join(sysfs, "block", "rbd"+id)); err != nil {
			t.Fatal(err)
		}
	}
	var s MappingStates
	at := time.Date(2026, 12, 25, 6, 0, 0, 0, time.UTC)
	check := func(what string, want ...string) {
		t.Helper()
		ms, err := ListRBDMappings(sysfs)
		at = at.Add(10 * time.Millisecond)
		if got := s.Writable(at, ms); err != nil || !slices.Equal(got, want) {
			t.Errorf("%s: the clients that write are %v (%v), want %v", what, got, err, want)
		}
	}
	add("0", "client1", "0")
	add("1", "client2", "1")
	check("a source and a read-only target", "client1")
	remove("0")
	remove("1")
	check("both are being unmapped", "client1")
	add("2", "client3", "0")
	remove("2")
	check("a mapping never seen with a device", "client1", "client3")
	const want = "[client1 () writable 06:00:00.010 to 06:00:00.010 client2 () read-only 06:00:00.010 to 06:00:00.010" +
		" client1 () without a device 06:00:00.020 to 06:00:00.030 client2 () without a device 06:00:00.020 to 06:00:00.030" +
		" client3 () without a device 06:00:00.030 to 06:00:00.030]"
	if got := fmt.Sprintf("%v", s); got != want {
		t.Errorf("the clients were %s, want %s", got, want)
	}
}

// A target's read-only mapping is seen before it has its block device, which is no
// second writer once the next sample shows what it is. One that turns out writable, or
// that never shows a device, was one from the start.
func TestKnownOnceTheDeviceIsThere(t *testing.T) {
	for next, want := range map[string]int{"read-only": 1, "writable": 2, "": 2} {
		var s MappingStates
		var w HolderStates
		at := time.Date(2026, 12, 28, 3, 0, 0, 0, time.UTC)
		sample := func(ms ...RBDMapping) {
			at = at.Add(10 * time.Millisecond)
			w.Add(at, s.Writable(at, ms), nil)
		}
		source := RBDMapping{ID: "0", ClientID: "client1"}
		sample(source)
		sample(source, RBDMapping{ID: "1", ClientID: "client2", NoDevice: true})
		sample(source, RBDMapping{ID: "1", ClientID: "client2", NoDevice: true})
		if next != "" {
			sample(source, RBDMapping{ID: "1", ClientID: "client2", ReadOnly: next == "read-only"})
			sample(source, RBDMapping{ID: "1", ClientID: "client2", NoDevice: true})
		}
		before := fmt.Sprintf("%+v", w)
		most := 0
		for _, st := range s.Known(w).States {
			most = max(most, len(st.Clients))
		}
		if most != want {
			t.Errorf("a mapping that is %q once it has its device: %d writers at once, want %d", next, most, want)
		}
		if after := fmt.Sprintf("%+v", w); after != before {
			t.Errorf("Known changed what was sampled: %s, before %s", after, before)
		}
	}
}

// A mapping goes while its attributes are read: the volume's name is there still,
// the client is not. That is no writer without a name.
func TestListRBDMappingsWhileOneGoes(t *testing.T) {
	sysfs := t.TempDir()
	dir := filepath.Join(sysfs, "bus", "rbd", "devices")
	for path, content := range map[string]string{"1/pool_ns": "v-abc", "1/client_id": "client1", "2/pool_ns": "v-abc"} {
		p := filepath.Join(dir, path)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// Any other failure to read the client hides no mapping.
	if err := os.MkdirAll(filepath.Join(dir, "3", "client_id"), 0o755); err != nil {
		t.Fatal(err)
	}
	ms, err := ListRBDMappings(sysfs)
	if err != nil || len(ms) != 2 || ms[0].ClientID != "client1" || ms[1].ID != "3" {
		t.Errorf("the mappings are %+v (%v), want 1 and 3", ms, err)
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
