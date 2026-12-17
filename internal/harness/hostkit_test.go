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

func TestMissingModules(t *testing.T) {
	sysfs := t.TempDir()
	for _, m := range []string{"rbd", "act_gact"} {
		if err := os.MkdirAll(filepath.Join(sysfs, "module", m), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	got := MissingModules(sysfs, []string{"rbd", "act-gact", "vxlan"})
	if want := []string{"vxlan"}; !slices.Equal(got, want) {
		t.Errorf("MissingModules = %v, want %v (dashes are underscores in /sys/module)", got, want)
	}
}

func TestHostkitRef(t *testing.T) {
	if got := HostkitRef("abc1234"); got != "localhost/ectobase-e2e/hostkit:abc1234" {
		t.Errorf("HostkitRef = %q", got)
	}
}

func TestHostkitArgs(t *testing.T) {
	got := hostkitArgs("ectobase-e2e-hostkit-1", "img:tag", []string{"--entrypoint", "/x"}, "-c", "true")
	want := []string{"run", "--rm", "--name", "ectobase-e2e-hostkit-1", "--network", "none", "--privileged",
		"--label", ContainerLabel + "=1", "--entrypoint", "/x", "img:tag", "-c", "true"}
	if !slices.Equal(got, want) {
		t.Errorf("hostkitArgs =\n%q\nwant\n%q", got, want)
	}
}

// rbdSysfs makes a fake /sys/bus/rbd with mappings id → {pool,
// config_info}.
func rbdSysfs(t *testing.T, ms map[string][2]string) string {
	t.Helper()
	sysfs := t.TempDir()
	for id, m := range ms {
		dir := filepath.Join(sysfs, "bus", "rbd", "devices", id)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "pool"), []byte(m[0]+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "config_info"), []byte(m[1]+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return sysfs
}

const mon = "172.18.254.211"

func suiteConfig(mons, name string) string {
	return mons + " name=" + name + ",key=client." + name + ",noshare,ms_mode=prefer-crc,mount_timeout=30,_pool_ns=v-abc ectobase img -"
}

// The script unmaps a mapping only after it checked again, as root, that
// it is the suite's: pool ectobase, a client ecto-*, the suite's monitor.
func TestUnmapScriptChecksEachMapping(t *testing.T) {
	sysfs := rbdSysfs(t, map[string][2]string{
		"3": {"ectobase", suiteConfig(mon+":3300", "ecto-a1")},
		"4": {"ectobase", suiteConfig("172.18.255.2:3300", "ecto-a2")},          // another monitor
		"5": {"ectobase", suiteConfig("72.18.254.211:3300", "ecto-a3")},         // a monitor that only ends like it
		"6": {"rbd", suiteConfig(mon+":3300", "ecto-a4")},                       // another pool
		"7": {"ectobase", suiteConfig(mon+":3300", "admin")},                    // another client
		"8": {"ectobase", suiteConfig("10.0.0.1:3300,"+mon+":3300", "ecto-a5")}, // the suite's among others
	})
	ids := []string{"3", "4", "5", "6", "7", "9"} // 9 went meanwhile
	out, err := Run(t.Context(), "sh", "-c", unmapScript(sysfs, ids, mon))
	if err != nil {
		t.Fatalf("the script failed: %v", err)
	}
	got, err := os.ReadFile(filepath.Join(sysfs, "bus", "rbd", "remove_single_major"))
	if err != nil || string(got) != "3 force\n" {
		t.Errorf("remove_single_major = %q, %v; want only %q", got, err, "3 force\n")
	}
	for _, id := range []string{"rbd4", "rbd5", "rbd6", "rbd7"} {
		if !strings.Contains(out, id+": ") {
			t.Errorf("the script does not say that it left %s alone:\n%s", id, out)
		}
	}
	out, err = Run(t.Context(), "sh", "-c", unmapScript(sysfs, []string{"8"}, mon))
	if got, _ := os.ReadFile(filepath.Join(sysfs, "bus", "rbd", "remove_single_major")); err != nil || string(got) != "8 force\n" {
		t.Errorf("mapping 8 (the suite's monitor among others): %q, %v, %q; want it unmapped", got, err, out)
	}
}

func TestUnmapScriptFailsWhenAnUnmapFails(t *testing.T) {
	sysfs := rbdSysfs(t, map[string][2]string{"3": {"ectobase", suiteConfig(mon+":3300", "ecto-a1")}})
	// A directory cannot be written: the unmap fails.
	if err := os.MkdirAll(filepath.Join(sysfs, "bus", "rbd", "remove_single_major"), 0o755); err != nil {
		t.Fatal(err)
	}
	_, err := Run(t.Context(), "sh", "-c", unmapScript(sysfs, []string{"3"}, mon))
	if ExitCode(err) != 1 || !strings.Contains(Stderr(err), "unmapping rbd3 failed") {
		t.Fatalf("the script with a failing unmap = %v; want status 1 and the failure on stderr", err)
	}
}

// provider-evpn's chart (0ef5c43) loads nf_tables, nft_ct and
// nft_meta_bridge for the agent's nftables table; its init container
// cannot load them in a kind node, so the harness must.
func TestModulesCoverEvpnNftables(t *testing.T) {
	for _, m := range []string{"rbd", "vxlan", "bridge", "tun", "sch_ingress", "cls_bpf", "act_gact", "nf_tables", "nft_ct", "nft_meta_bridge"} {
		if !slices.Contains(Modules, m) {
			t.Errorf("Modules lacks %s", m)
		}
	}
}
