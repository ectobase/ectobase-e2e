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

func TestLiveMigrationIsOptIn(t *testing.T) {
	for v, want := range map[string]bool{"": false, "0": false, "1": true} {
		t.Setenv(LiveMigrationEnv, v)
		if got, err := LiveMigrationWanted(); err != nil || got != want {
			t.Errorf("%s=%q: %v, %v; want %v", LiveMigrationEnv, v, got, err, want)
		}
		if err := (&Env{LiveMigration: want}).CheckLiveMigration(); err != nil {
			t.Errorf("%s=%q on such an environment: %v", LiveMigrationEnv, v, err)
		}
		if err := (&Env{LiveMigration: !want}).CheckLiveMigration(); err == nil {
			t.Errorf("%s=%q passes on an environment made with the opposite", LiveMigrationEnv, v)
		}
	}
	t.Setenv(LiveMigrationEnv, "yes")
	if _, err := LiveMigrationWanted(); err == nil {
		t.Errorf("%s=yes passes: it would silently stay off", LiveMigrationEnv)
	}
}

// Off, nothing of the opt-in reaches a release.
func TestLiveMigrationChangesNothingWhenOff(t *testing.T) {
	off := &Env{Repo: "/r", Charts: "/c"}
	on := &Env{Repo: "/r", Charts: "/c", LiveMigration: true}
	ch := func(e *Env) []string { return cellReleases(e, CellA, "[]")[1] }
	if got := strings.Join(ch(off), " "); strings.Contains(got, "live") {
		t.Errorf("off, the cloud-hypervisor release is %s", got)
	}
	if got := ch(on); !slices.Equal(got, append(ch(off), "-f", "/r/values/live-ch.yaml")) {
		t.Errorf("on, the cloud-hypervisor release is %v; want the default's and live-ch.yaml last", got)
	}
	if off.liveValues("ceph") != nil {
		t.Errorf("off: %v", off.liveValues("ceph"))
	}
}

func TestLiveMigrationMissing(t *testing.T) {
	pool := func(caps ...string) (p ProviderObject) { p.Status.Capabilities = caps; return p }
	host := func(live, group string) Host {
		return Host{Metadata: Meta{Name: "h", Labels: map[string]string{liveMigrationLabel: live, migrationGroupLabel: group}}}
	}
	good := []Host{host("true", "g"), host("true", "g")}
	if err := liveMigrationMissing(pool("oci-disk", "writer-handoff"), good); err != nil {
		t.Errorf("all support it: %v", err)
	}
	for name, err := range map[string]error{
		"ceph without the handoff":      liveMigrationMissing(pool("oci-disk"), good),
		"a host without live migration": liveMigrationMissing(pool("writer-handoff"), []Host{good[0], host("", "g")}),
		"two migration groups":          liveMigrationMissing(pool("writer-handoff"), []Host{good[0], host("true", "x")}),
		"no migration group":            liveMigrationMissing(pool("writer-handoff"), []Host{host("true", "")}),
	} {
		if err == nil {
			t.Errorf("%s passes", name)
		}
	}
}

const (
	attA = "0b8f1f6e-3c1d-4a55-9d2e-0123456789ab"
	attB = "1b8f1f6e-3c1d-4a55-9d2e-0123456789ab"
	attC = "4c2c4452-4844-4483-b2e4-937acbb4fc93.2" // a cell's own
)

// dmSysfs is a sysfs with device-mapper devices: kernel name → name, UUID
// and what each maps.
func dmSysfs(t *testing.T, devs map[string][3]string) string {
	t.Helper()
	sysfs := rbdSysfs(t, map[string][2]string{
		"3": {"ectobase", suiteConfig(mon+":3300", "ecto-a1")},
		"6": {"rbd", suiteConfig(mon+":3300", "ecto-a4")},
	})
	for kernel, d := range devs {
		dir := filepath.Join(sysfs, "block", kernel)
		for _, p := range []string{"dm", "slaves"} {
			if err := os.MkdirAll(filepath.Join(dir, p), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		for attr, v := range map[string]string{"dm/name": d[0], "dm/uuid": d[1], "slaves/" + d[2]: ""} {
			if attr == "slaves/" {
				continue
			}
			if err := os.WriteFile(filepath.Join(dir, attr), []byte(v+"\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	return sysfs
}

func TestListDMDevicesOnlyTheProviders(t *testing.T) {
	sysfs := dmSysfs(t, map[string][3]string{
		"dm-0": {"cryptroot", "CRYPT-LUKS2-x-cryptroot", "nvme0n1p2"},
		"dm-1": {"ectobase-" + attA, "ectobase-krbd-" + attA, "rbd3"},
		"dm-2": {"ectobase-" + attB, "LVM-abc", "sda"},
		"dm-3": {"vg-root", "ectobase-krbd-" + attB, "sda"},
		"dm-4": {"ectobase-data", "ectobase-krbd-data", "sda"},
		"dm-5": {"ectobase-" + attC, "ectobase-krbd-" + attC, "rbd1"},
		"dm-6": {"ectobase-" + attC, "ectobase-krbd-" + attA, "rbd1"},
		"dm-7": {"ectobase-" + attA + ".3", "ectobase-krbd-" + attA, "rbd1"},
		"dm-8": {"ectobase-" + attA + ".", "ectobase-krbd-" + attA + ".", "rbd1"},
		"dm-9": {"ectobase-" + attA + ".2.x", "ectobase-krbd-" + attA + ".2.x", "rbd1"},
	})
	got, err := ListDMDevices(sysfs)
	if err != nil || !slices.Equal(got, []DMDevice{{Kernel: "dm-1", Attachment: attA}, {Kernel: "dm-5", Attachment: attC}}) {
		t.Fatalf("ListDMDevices = %+v, %v; want only dm-1 and dm-5", got, err)
	}
}

func TestRemoveDMScriptChecksEachDevice(t *testing.T) {
	sysfs := dmSysfs(t, map[string][3]string{
		"dm-1": {"ectobase-" + attA, "ectobase-krbd-" + attA, "rbd3"},
		"dm-2": {"vg-root", "LVM-abc", "sda"},                         // renumbered since it was listed
		"dm-3": {"ectobase-" + attB, "ectobase-krbd-" + attB, "sda"},  // over a disk that is no rbd
		"dm-4": {"ectobase-" + attB, "ectobase-krbd-" + attB, "rbd6"}, // over another pool's
		"dm-5": {"ectobase-" + attC, "ectobase-krbd-" + attC, "rbd3"},
		"dm-6": {"ectobase-" + attA + ".2", "ectobase-krbd-" + attC, "rbd3"}, // another attachment's by its UUID
	})
	bin := t.TempDir()
	calls := filepath.Join(bin, "calls")
	if err := os.WriteFile(filepath.Join(bin, "dmsetup"), []byte("#!/bin/sh\necho \"$@\" >>"+calls+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	devs := []DMDevice{{"dm-1", attA}, {"dm-2", attB}, {"dm-3", attB}, {"dm-4", attB}, {"dm-5", attC}, {"dm-6", attA + ".2"}, {"dm-9", attA}} // dm-9 went meanwhile
	out, err := Run(t.Context(), "sh", "-c", removeDMScript(sysfs, devs))
	if err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(calls)
	const remove = "remove --noudevsync --noudevrules --retry ectobase-"
	if want := remove + attA + "\n" + remove + attC + "\n"; string(got) != want {
		t.Errorf("dmsetup ran with %q, want only %q", got, want)
	}
	for _, d := range []string{"dm-2", "dm-3", "dm-4", "dm-6"} {
		if !strings.Contains(out, d+": not the suite's") {
			t.Errorf("the script does not say that it left %s alone:\n%s", d, out)
		}
	}
}
