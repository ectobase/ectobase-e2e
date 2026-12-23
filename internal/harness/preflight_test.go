// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package harness

import (
	"strings"
	"testing"
)

func TestCheckDockerInfo(t *testing.T) {
	root, problems := CheckDockerInfo(`2|["name=seccomp,profile=builtin","name=cgroupns"]|/var/lib/docker`)
	if root != "/var/lib/docker" || len(problems) != 0 {
		t.Errorf("rootful v2: %q, %v; want /var/lib/docker and no problems", root, problems)
	}
	_, problems = CheckDockerInfo(`1|["name=rootless","name=seccomp,profile=builtin"]|/home/u/.local/share/docker`)
	if len(problems) != 2 || !strings.Contains(problems[0], "cgroup v1") || !strings.Contains(problems[1], "rootless") {
		t.Errorf("rootless v1: %v; want both problems", problems)
	}
	if _, problems = CheckDockerInfo("garbage"); len(problems) != 1 {
		t.Errorf("garbage: %v; want one problem", problems)
	}
}

func TestMinFreeGiB(t *testing.T) {
	t.Setenv("E2E_MIN_FREE_GIB", "")
	if got, err := MinFreeGiB(); err != nil || got != 20 {
		t.Errorf("default MinFreeGiB = %d, want 20", got)
	}
	t.Setenv("E2E_MIN_FREE_GIB", "3")
	if got, err := MinFreeGiB(); err != nil || got != 3 {
		t.Errorf("MinFreeGiB with 3 = %d", got)
	}
}

func TestFreeSpace(t *testing.T) {
	dir := t.TempDir()
	if p := FreeSpace(0, dir, dir); len(p) != 0 {
		t.Errorf("FreeSpace(0) = %v, want none", p)
	}
	p := FreeSpace(1<<20, dir, dir) // 1 PiB
	if len(p) != 1 || !strings.Contains(p[0], "E2E_MIN_FREE_GIB") {
		t.Errorf("FreeSpace(1 PiB) of one filesystem twice = %v, want one problem", p)
	}
	if p := FreeSpace(1, "/nonexistent/e2e"); len(p) != 1 {
		t.Errorf("FreeSpace of a missing path = %v, want one problem", p)
	}
}

func TestMinFreeGiBRefusesGarbage(t *testing.T) {
	for _, v := range []string{"fifteen", "-1", "1.5"} {
		t.Setenv("E2E_MIN_FREE_GIB", v)
		if _, err := MinFreeGiB(); err == nil {
			t.Errorf("MinFreeGiB with %q succeeded; want an error", v)
		}
	}
}

func TestCheckDockerInfoRefusesUsernsRemap(t *testing.T) {
	_, problems := CheckDockerInfo(`2|["name=seccomp,profile=builtin","name=userns","name=cgroupns"]|/var/lib/docker/100000.100000`)
	if len(problems) != 1 || !strings.Contains(problems[0], "userns") {
		t.Errorf("userns-remap: %v; want one problem naming userns", problems)
	}
}
