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

func TestLocalEphemeralIsOptIn(t *testing.T) {
	for v, want := range map[string]bool{"": false, "0": false, "1": true} {
		t.Setenv(LocalEphemeralEnv, v)
		if got, err := LocalEphemeralWanted(); err != nil || got != want {
			t.Errorf("%s=%q: %v, %v; want %v", LocalEphemeralEnv, v, got, err, want)
		}
		if err := (&Env{LocalEphemeral: want}).CheckOptIns(); err != nil {
			t.Errorf("%s=%q on such an environment: %v", LocalEphemeralEnv, v, err)
		}
		if err := (&Env{LocalEphemeral: !want}).CheckOptIns(); err == nil {
			t.Errorf("%s=%q passes on an environment made with the opposite", LocalEphemeralEnv, v)
		}
	}
}

// Off, nothing of the opt-in is built, installed or waited for. On, each list has it
// besides what the suite always has.
func TestLocalEphemeralLists(t *testing.T) {
	off, on := &Env{Repo: "/r", Charts: "/c"}, &Env{Repo: "/r", Charts: "/c", LocalEphemeral: true}
	if len(off.images()) != len(Images) || len(on.images()) != len(Images)+2 {
		t.Errorf("%d images off, %d on; the suite has %d", len(off.images()), len(on.images()), len(Images))
	}
	if slices.Contains(off.modules(), "xfs") || !slices.Contains(on.modules(), "xfs") || !slices.Contains(on.modules(), "loop") {
		t.Errorf("modules off: %v, on: %v", off.modules(), on.modules())
	}
	if len(off.cellProviders()) != 2 || len(on.cellProviders()) != 3 {
		t.Errorf("providers of the cells off: %v, on: %v", off.cellProviders(), on.cellProviders())
	}
	if len(off.centralProviders()) != 2 || len(on.centralProviders()) != 3 {
		t.Errorf("central's providers off: %v, on: %v", off.centralProviders(), on.centralProviders())
	}
	ch := func(e *Env) []string { return cellReleases(e, CellA, "[]")[1] }
	if got := ch(on); !slices.Equal(got, append(ch(off), "-f", "/r/values/local-ephemeral-ch.yaml")) {
		t.Errorf("on, the cloud-hypervisor release is %v; want the default's and local-ephemeral-ch.yaml last", got)
	}
}

// A host without the driver is not ready for the environment that has it.
func TestHostNeedsTheLocalEphemeralPlugin(t *testing.T) {
	var h Host
	h.Metadata.Name = "h"
	h.Status.NetworkPlugins = []HostPlugin{{Name: NetworkPlugin, Ready: true}}
	h.Status.VolumePlugins = []HostPlugin{{Name: "ceph.ectobase.dev", Ready: true, Drivers: []string{VolumeDriver}}}
	err := (&Env{LocalEphemeral: true}).providersNotReady(h, nil)
	if err == nil || !strings.Contains(err.Error(), "driver "+LocalEphemeralDriver) {
		t.Errorf("a host without the plugin of the local ephemeral disks: %v", err)
	}
}

func TestListLocalDiskLoops(t *testing.T) {
	sysfs := t.TempDir()
	for dev, file := range map[string]string{
		"loop0": "/var/lib/snapd/snaps/x.snap",
		"loop1": "/var/lib/docker/volumes/x/_data/lib/ectobase-e2e-local-disks.img",
		"loop2": "/var/lib/ectobase-e2e-local-disks.img (deleted)",
	} {
		dir := filepath.Join(sysfs, "block", dev, "loop")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "backing_file"), []byte(file+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(filepath.Join(sysfs, "block", "loop3"), 0o755); err != nil { // no file
		t.Fatal(err)
	}
	got, err := ListLocalDiskLoops(sysfs)
	if err != nil || !slices.Equal(got, []string{"loop1", "loop2"}) {
		t.Errorf("ListLocalDiskLoops = %v, %v; want loop1 and loop2", got, err)
	}
}
