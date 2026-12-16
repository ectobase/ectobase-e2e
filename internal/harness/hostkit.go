// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package harness

import (
	"context"
	"fmt"
	"log"
	"path/filepath"
	"slices"
	"strings"
)

// Modules are the kernel modules the providers need: krbd (rbd, with
// libceph), and the evpn fabric's devices, taps and tap guards
// (provider-evpn docs/operations.md, Host requirements).
var Modules = []string{"rbd", "vxlan", "bridge", "tun", "sch_ingress", "cls_bpf", "act_gact"}

// NixOSModules is the booted NixOS system's module tree; it links into
// /nix/store. Elsewhere the tree is /lib/modules.
const NixOSModules = "/run/booted-system/kernel-modules/lib/modules"

// HostkitRef is the hostkit image (flake output image-e2e-hostkit) of tag.
func HostkitRef(tag string) string { return "localhost/ectobase-e2e/hostkit:" + tag }

// ensureDockerImage loads ref into Docker with load and records it as this
// run's (Down removes it). With always false, an image Docker already has
// is kept and not recorded: the Ceph test image, whose fixed tag names one
// content and which was on this host before the suite. The suite's own
// images pass always: their tag is a revision, and a -dirty one names
// whatever the working tree held at its build, so an existing tag may hold
// an older build (docker load of the same layers is quick).
func ensureDockerImage(ctx context.Context, e *Env, ref string, always bool, load func() error) error {
	if !always {
		if _, err := Run(ctx, "docker", "image", "inspect", "--format", "{{.Id}}", ref); err == nil {
			return nil
		}
	}
	if err := load(); err != nil {
		return fmt.Errorf("loading %s: %w", ref, err)
	}
	if slices.Contains(e.LoadedImages, ref) {
		return nil
	}
	return e.AddLoadedImage(ref)
}

// EnsureHostkit makes sure Docker has the hostkit image and returns it.
func EnsureHostkit(ctx context.Context, e *Env, n *Nix) (string, error) {
	tag := e.Tags["e2e"]
	if tag == "" {
		t, err := n.Eval(ctx, "image-e2e-hostkit.imageTag")
		if err != nil {
			return "", err
		}
		tag = t
		e.Tags["e2e"] = tag
	}
	ref := HostkitRef(tag)
	return ref, ensureDockerImage(ctx, e, ref, true, func() error {
		p, err := n.Path(ctx, "image-e2e-hostkit")
		if err != nil {
			return err
		}
		_, err = Run(ctx, "docker", "load", "-i", p)
		return err
	})
}

// hostkit runs script with the hostkit's sh in a privileged container:
// the host's root, its kernel, its /sys.
func hostkit(ctx context.Context, e *Env, n *Nix, script string) (string, error) {
	ref, err := EnsureHostkit(ctx, e, n)
	if err != nil {
		return "", err
	}
	return Run(ctx, "docker", "run", "--rm", "--privileged", "--label", ContainerLabel+"=1", ref, "-c", script)
}

// MissingModules returns those of mods without /sys/module/<name> under
// sysfs (dashes become underscores there).
func MissingModules(sysfs string, mods []string) []string {
	var out []string
	for _, m := range mods {
		if !exists(filepath.Join(sysfs, "module", strings.ReplaceAll(m, "-", "_"))) {
			out = append(out, m)
		}
	}
	return out
}

// LoadModules loads the missing Modules into the host's kernel with the
// hostkit's static modprobe, privileged, from the host's module tree (on
// NixOS the booted system's, with /nix/store, which it links into). It
// runs before any chart: a VM unit started before rbd was loaded can
// never open a krbd device (systemd resolves DeviceAllow=block-* at unit
// start; provider-cloud-hypervisor docs/operations.md).
func LoadModules(ctx context.Context, e *Env, n *Nix) error {
	missing := MissingModules("/sys", Modules)
	if len(missing) == 0 {
		log.Printf("modules: all loaded")
		return nil
	}
	ref, err := EnsureHostkit(ctx, e, n)
	if err != nil {
		return err
	}
	mounts := []string{"-v", "/lib/modules:/lib/modules:ro"}
	if exists(NixOSModules) {
		mounts = []string{"-v", NixOSModules + ":/lib/modules:ro", "-v", "/nix/store:/nix/store:ro"}
	}
	args := []string{"run", "--rm", "--privileged", "--label", ContainerLabel + "=1", "--entrypoint", "/opt/e2e/bin/modprobe"}
	args = append(append(args, mounts...), ref, "-a")
	if _, err := Run(ctx, "docker", append(args, missing...)...); err != nil {
		return err
	}
	log.Printf("modules: loaded %s", strings.Join(missing, " "))
	return nil
}

// unmapScript force-unmaps ms (the device may still be open: its VM was
// killed with its node).
func unmapScript(ms []RBDMapping) string {
	var b strings.Builder
	for _, m := range ms {
		fmt.Fprintf(&b, "echo '%s force' > /sys/bus/rbd/remove_single_major || echo 'unmapping rbd%s failed' >&2\n", m.ID, m.ID)
	}
	return b.String()
}

// UnmapSuiteRBD force-unmaps every krbd mapping of the suite's pool. The
// mappings are the host kernel's and outlive the kind nodes.
func UnmapSuiteRBD(ctx context.Context, e *Env, n *Nix) error {
	ms, err := ListRBDMappings("/sys")
	if err != nil {
		return err
	}
	suite := SuiteMappings(ms)
	if len(suite) == 0 {
		return nil
	}
	if _, err := hostkit(ctx, e, n, unmapScript(suite)); err != nil {
		return err
	}
	if ms, err = ListRBDMappings("/sys"); err != nil {
		return err
	}
	if left := SuiteMappings(ms); len(left) > 0 {
		return fmt.Errorf("%d krbd mappings of pool %s are still there after a forced unmap", len(left), CephPool)
	}
	return nil
}
