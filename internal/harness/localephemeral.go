// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package harness

import (
	"context"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// LocalEphemeralEnv is the opt-in for the local ephemeral disks: with "1", Up also
// installs provider-local-ephemeral, whose disks are files on the VM's own host. Off
// (unset, "" or "0"), nothing of it is built or installed.
//
// On, it changes three more things:
//   - each host gets a file system for the disks (MakeLocalDisks), so Up needs the
//     kernel modules loop and xfs;
//   - cloud-hypervisor may write there (values/local-ephemeral-ch.yaml);
//   - the registry asks for no login, because this provider takes public images only.
//     The pull Secret of the other tests is still there, and nobody asks for it.
const LocalEphemeralEnv = "E2E_LOCAL_EPHEMERAL"

const (
	// LocalEphemeralPool is the VolumePool of the local ephemeral disks, and
	// LocalEphemeralDriver their driver, which a host's volume plugin must serve.
	LocalEphemeralPool   = "local-ephemeral"
	LocalEphemeralDriver = "local-ephemeral"
	// localDisksDir is where the volumeplugin keeps the disks on a host. The chart's
	// default.
	localDisksDir = "/var/lib/ectobase/local-ephemeral"
	// localDisksFile is the file on a host that holds the file system of localDisksDir,
	// and localDisksSize its size. It takes room only as it is written. Its name is in
	// /sys/block/loop*/loop/backing_file, by which VerifyClean knows it.
	localDisksFile = "/var/lib/ectobase-e2e-local-disks.img"
	localDisksSize = "8g"
)

// localEphemeralImages are the images of provider-local-ephemeral.
var localEphemeralImages = []Image{
	{"image-ectobase-local-ephemeral-volumeprovider", "local-ephemeral", Infra},
	{"image-ectobase-local-ephemeral-volumeplugin", "local-ephemeral", Hosts},
}

// optIn reads the opt-in env: 1 (on) or 0 (off, the default).
func optIn(env string) (bool, error) {
	switch v := os.Getenv(env); v {
	case "", "0":
		return false, nil
	case "1":
		return true, nil
	default:
		return false, fmt.Errorf("%s=%q: want 1 (on) or 0 (off)", env, v)
	}
}

// LocalEphemeralWanted reads LocalEphemeralEnv.
func LocalEphemeralWanted() (bool, error) { return optIn(LocalEphemeralEnv) }

// images are the images that e's cluster runs.
func (e *Env) images() []Image {
	if !e.LocalEphemeral {
		return Images
	}
	return slices.Concat(Images, localEphemeralImages)
}

// modules are the kernel modules that e needs.
func (e *Env) modules() []string {
	if !e.LocalEphemeral {
		return Modules
	}
	return slices.Concat(Modules, []string{"loop", "xfs"})
}

// cellProviders are the providers that serve the cells of e directly.
func (e *Env) cellProviders() []cellProvider {
	if !e.LocalEphemeral {
		return cellProviders
	}
	return slices.Concat(cellProviders, []cellProvider{
		{KindVolumePool, LocalEphemeralPool, "system:provider:volumepool/" + LocalEphemeralPool, "local-ephemeral-volumeprovider-cells"},
	})
}

// centralProviders are the providers registered in e's central.
func (e *Env) centralProviders() []CentralProvider {
	if !e.LocalEphemeral {
		return CentralProviders
	}
	return slices.Concat(CentralProviders, []CentralProvider{{KindVolumePool, LocalEphemeralPool, ResVolumePool}})
}

// volumeDrivers are the drivers that every host of e serves.
func (e *Env) volumeDrivers() []string {
	if !e.LocalEphemeral {
		return []string{VolumeDriver}
	}
	return []string{VolumeDriver, LocalEphemeralDriver}
}

// localEphemeralValues are helm's extra arguments for cloud-hypervisor's release: the
// directory of the disks, which its VMs may write.
func (e *Env) localEphemeralValues() []string {
	if !e.LocalEphemeral {
		return nil
	}
	return []string{"-f", e.values("local-ephemeral-ch")}
}

// localEphemeralRelease are helm's arguments for provider-local-ephemeral's release: the
// volumeprovider in central, and the volumeplugin on every host.
func localEphemeralRelease(e *Env) []string {
	return []string{"install", "local-ephemeral", e.chart("local-ephemeral"), "-n", SystemNamespace,
		"-f", e.values("local-ephemeral"), "--set", "image.tag=" + e.Tags["local-ephemeral"], "--timeout", "5m"}
}

// installLocalEphemeral installs provider-local-ephemeral, if e has it.
func installLocalEphemeral(ctx context.Context, e *Env) error {
	if !e.LocalEphemeral {
		return nil
	}
	_, err := e.Helm(ctx, localEphemeralRelease(e)...)
	return err
}

// MakeLocalDisks gives each host a file system for the local ephemeral disks. The plugin
// clones each disk from its image, which needs XFS or btrfs, and Docker's storage is
// often on neither. So each host gets a file in its own /var with XFS in it, mounted
// through a loop device of the host's kernel. The mount is in the kind node's mount
// namespace and the loop device goes with it (autoclear), so both end with the node.
func MakeLocalDisks(ctx context.Context, e *Env, n *Nix) error {
	if !e.LocalEphemeral {
		return nil
	}
	ref, err := EnsureHostkit(ctx, e, n)
	if err != nil {
		return err
	}
	for _, h := range AllHosts() {
		if _, err := runHostkit(ctx, ref, []string{"--volumes-from", h}, "-c", formatLocalDisks); err != nil {
			return fmt.Errorf("making the file system for %s's local disks: %w", h, err)
		}
		if _, err := Run(ctx, "docker", "exec", h, "sh", "-ec", mountLocalDisks); err != nil {
			return fmt.Errorf("mounting the file system for %s's local disks: %w", h, err)
		}
	}
	log.Printf("local disks: %s of XFS on each host, at %s", localDisksSize, localDisksDir)
	return nil
}

// formatLocalDisks makes the file and the file system in it. The features are those of
// Linux 5.10, so that every kernel since then mounts it (xfs.conf, nix/images.nix).
const formatLocalDisks = "mkfs.xfs -q -c options=/opt/e2e/etc/xfs.conf -d file=1,name=" + localDisksFile + ",size=" + localDisksSize

// mountLocalDisks mounts the file. A kind node has only the device nodes that the host
// had when it started, and the kernel picks the loop device, so all of the first 256 get
// one.
const mountLocalDisks = `mkdir -p ` + localDisksDir + `
test -e /dev/loop-control || mknod /dev/loop-control c 10 237
i=0
while [ $i -lt 256 ]; do
  test -e /dev/loop$i || mknod /dev/loop$i b 7 $i
  i=$((i + 1))
done
mount -o loop,noatime ` + localDisksFile + " " + localDisksDir

// ListLocalDiskLoops lists the loop devices under sysfs that hold a localDisksFile.
func ListLocalDiskLoops(sysfs string) ([]string, error) {
	files, err := filepath.Glob(filepath.Join(sysfs, "block", "loop*", "loop", "backing_file"))
	if err != nil {
		return nil, err
	}
	var out []string
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			continue // it was detached meanwhile
		}
		// The kernel appends " (deleted)" once the file is gone.
		if name := strings.TrimSuffix(strings.TrimSpace(string(b)), " (deleted)"); filepath.Base(name) == filepath.Base(localDisksFile) {
			out = append(out, filepath.Base(filepath.Dir(filepath.Dir(f))))
		}
	}
	return out, nil
}
