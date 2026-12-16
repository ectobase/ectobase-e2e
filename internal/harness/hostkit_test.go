// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package harness

import (
	"os"
	"path/filepath"
	"slices"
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

func TestUnmapScript(t *testing.T) {
	got := unmapScript([]RBDMapping{{ID: "3"}, {ID: "11"}})
	want := "echo '3 force' > /sys/bus/rbd/remove_single_major || echo 'unmapping rbd3 failed' >&2\n" +
		"echo '11 force' > /sys/bus/rbd/remove_single_major || echo 'unmapping rbd11 failed' >&2\n"
	if got != want {
		t.Errorf("unmapScript =\n%s\nwant\n%s", got, want)
	}
}
