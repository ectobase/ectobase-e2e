// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package harness

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"net"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// Modules are the kernel modules the providers need: krbd (rbd, with
// libceph), dm_mod (a migration target's device-mapper staging, which the
// ceph volumeplugin's init container wants loaded whether or not live
// migration is on), and the evpn fabric's devices, taps, tap guards and the node
// agent's nftables table (nf_tables, nft_ct, nft_meta_bridge), which keeps
// its bridges' frames out of the host's conntrack and NAT
// (https://evpn.ectobase.dev/install/requirements/).
var Modules = []string{"rbd", "dm_mod", "vxlan", "bridge", "tun", "sch_ingress", "cls_bpf", "act_gact", "nf_tables", "nft_ct", "nft_meta_bridge"}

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

// hostkitTimeout bounds a hostkit container's run. A run that outlives it
// (a write to the rbd bus that hangs) is removed with docker rm -f.
const hostkitTimeout = 2 * time.Minute

// hostkitArgs is docker run's command line for a hostkit container: named,
// so that a run that timed out can be removed; without a network; with
// the host's root, its kernel, its /sys (privileged).
func hostkitArgs(name, ref string, opts []string, args ...string) []string {
	a := []string{"run", "--rm", "--name", name, "--network", "none", "--privileged", "--label", ContainerLabel + "=1"}
	a = append(append(a, opts...), ref)
	return append(a, args...)
}

// runHostkit runs the hostkit image ref (see hostkitArgs), for at most
// hostkitTimeout.
func runHostkit(ctx context.Context, ref string, opts []string, args ...string) (string, error) {
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	name := "ectobase-e2e-hostkit-" + hex.EncodeToString(b)
	hctx, cancel := context.WithTimeout(ctx, hostkitTimeout)
	defer cancel()
	out, err := Run(hctx, "docker", hostkitArgs(name, ref, opts, args...)...)
	if err != nil && hctx.Err() != nil {
		// The docker CLI is gone; the container may not be.
		rctx, rcancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer rcancel()
		if _, rerr := Run(rctx, "docker", "rm", "-f", name); rerr != nil && !strings.Contains(Stderr(rerr), "No such container") {
			err = errors.Join(err, rerr)
		}
	}
	return out, err
}

// hostkit runs script with the hostkit's sh.
func hostkit(ctx context.Context, e *Env, n *Nix, script string) (string, error) {
	ref, err := EnsureHostkit(ctx, e, n)
	if err != nil {
		return "", err
	}
	return runHostkit(ctx, ref, nil, "-c", script)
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
// start; https://cloud-hypervisor.ectobase.dev/install/#hosts).
func LoadModules(ctx context.Context, e *Env, n *Nix) error {
	missing := MissingModules("/sys", e.modules())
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
	opts := append([]string{"--entrypoint", "/opt/e2e/bin/modprobe"}, mounts...)
	if _, err := runHostkit(ctx, ref, opts, append([]string{"-a"}, missing...)...); err != nil {
		return err
	}
	log.Printf("modules: loaded %s", strings.Join(missing, " "))
	return nil
}

// unmapScript force-unmaps the krbd mappings ids (the device may still be
// open: its VM was killed with its node) under sysfs, normally /sys. It
// checks each again right before its unmap, as root (config_info is
// root's only): the pool is the suite's, the client is a provider's
// (name=ecto-…), and mon, the suite's Ceph monitor, is among the
// monitors. Any other mapping is left alone, with a line on standard
// output. It ends with status 1 when an unmap failed.
func unmapScript(sysfs string, ids []string, mon string) string {
	monRE := `(^|,)` + strings.ReplaceAll(mon, ".", `\.`) + `:[0-9]+[, ]`
	var b strings.Builder
	b.WriteString("fail=0\n")
	fmt.Fprintf(&b, "for id in %s; do\n", strings.Join(ids, " "))
	fmt.Fprintf(&b, "  d=%s/bus/rbd/devices/$id\n", sysfs)
	b.WriteString("  test -e $d || continue\n")
	fmt.Fprintf(&b, "  if test \"$(cat $d/pool)\" = %s && grep -qE '%s' $d/config_info && grep -qE ' ([^ ]*,)?name=ecto-' $d/config_info; then\n", CephPool, monRE)
	fmt.Fprintf(&b, "    echo \"$id force\" > %s/bus/rbd/remove_single_major || { echo \"unmapping rbd$id failed\" >&2; fail=1; }\n", sysfs)
	b.WriteString("  else\n")
	fmt.Fprintf(&b, "    echo \"rbd$id: not the suite's (pool %s, client ecto-*, monitor %s); left alone\"\n", CephPool, mon)
	b.WriteString("  fi\ndone\nexit $fail\n")
	return b.String()
}

// CephMonitor is the suite's Ceph monitor address: the state's, or the
// Ceph container's on the kind network; "" when neither is known.
func CephMonitor(ctx context.Context, e *Env) string {
	if e.CephIP != "" {
		return e.CephIP
	}
	out, err := Run(ctx, "docker", "inspect", "--format", `{{with index .NetworkSettings.Networks "`+KindNetwork+`"}}{{.IPAddress}}{{end}}`, CephContainer)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(out)
}

// UnmapSuiteRBD force-unmaps every krbd mapping of the suite's pool,
// client and monitor (unmapScript). The mappings are the host kernel's and
// outlive the kind nodes.
func UnmapSuiteRBD(ctx context.Context, e *Env, n *Nix) error {
	ms, err := ListRBDMappings("/sys")
	if err != nil {
		return err
	}
	suite := SuiteMappings(ms)
	if len(suite) == 0 {
		return nil
	}
	mon := CephMonitor(ctx, e)
	if net.ParseIP(mon).To4() == nil {
		return fmt.Errorf("%d krbd mappings of pool %s, but the suite's Ceph monitor address is unknown (no state, no Ceph container): they are left alone", len(suite), CephPool)
	}
	ids := make([]string, len(suite))
	for i, m := range suite {
		ids[i] = m.ID
	}
	out, err := hostkit(ctx, e, n, unmapScript("/sys", ids, mon))
	if err != nil {
		return err
	}
	if ms, err = ListRBDMappings("/sys"); err != nil {
		return err
	}
	if left := SuiteMappings(ms); len(left) > 0 {
		return fmt.Errorf("%d krbd mappings of pool %s are still there after a forced unmap: %s", len(left), CephPool, strings.TrimSpace(out))
	}
	return nil
}
