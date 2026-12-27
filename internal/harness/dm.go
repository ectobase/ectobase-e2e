// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package harness

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// provider-ceph's device-mapper devices, one over the krbd mapping of every
// volume that a guest may write: name ectobase-<attachment>, UUID
// ectobase-krbd-<attachment> (https://ceph.ectobase.dev/how-it-works/#letting-go). Like
// the mappings they are the host kernel's and outlive the kind nodes.
const (
	dmNamePrefix = "ectobase-"
	dmUUIDPrefix = "ectobase-krbd-"
)

// attachmentID is an attachment's id (core's BackendAttachmentID): the UID of central's
// grant and, for what a cell runs by itself, a dot and the epoch of the cell's grant.
var attachmentID = regexp.MustCompile(`^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}(\.[1-9][0-9]*)?$`)

// DMDevice is one of the provider's device-mapper devices.
type DMDevice struct {
	// Kernel is its kernel name ("dm-7"), Attachment its attachment's id.
	Kernel, Attachment string
}

// ListDMDevices lists the provider's device-mapper devices under sysfs
// (normally "/sys"): only those whose name and UUID both are the
// provider's, for the same attachment. Any other (LVM, LUKS) is left out.
func ListDMDevices(sysfs string) ([]DMDevice, error) {
	entries, err := os.ReadDir(filepath.Join(sysfs, "block"))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []DMDevice
	for _, e := range entries {
		read := func(attr string) string {
			b, _ := os.ReadFile(filepath.Join(sysfs, "block", e.Name(), "dm", attr))
			return strings.TrimSpace(string(b))
		}
		att, ok := strings.CutPrefix(read("name"), dmNamePrefix)
		if ok && attachmentID.MatchString(att) && read("uuid") == dmUUIDPrefix+att {
			out = append(out, DMDevice{Kernel: e.Name(), Attachment: att})
		}
	}
	return out, nil
}

// removeDMScript removes the provider's devices devs. As root it checks
// each again right before: its name and its UUID are the attachment's, and
// whatever it maps is a krbd device of the suite's pool with a provider's
// client. Any other device is left alone, with a line on standard output.
// It ends with status 1 when a removal failed (a device still open).
func removeDMScript(sysfs string, devs []DMDevice) string {
	var b strings.Builder
	b.WriteString("fail=0\n")
	fmt.Fprintf(&b, `check() {
  d=%[1]s/block/$1
  test "$(cat $d/dm/name)" = "%[2]s$2" && test "$(cat $d/dm/uuid)" = "%[3]s$2" || return 1
  for s in $d/slaves/*; do
    test -e "$s" || continue
    r=${s##*/}; r=%[1]s/bus/rbd/devices/${r#rbd}
    test "$(cat $r/pool)" = %[4]s && grep -qE ' ([^ ]*,)?name=ecto-' $r/config_info || return 1
  done
}
`, sysfs, dmNamePrefix, dmUUIDPrefix, CephPool)
	for _, d := range devs {
		fmt.Fprintf(&b, `if test -e %[1]s/block/%[2]s; then
  if check %[2]s %[3]s 2>/dev/null; then
    dmsetup remove --noudevsync --noudevrules --retry %[4]s%[3]s || { echo "removing %[4]s%[3]s failed" >&2; fail=1; }
  else
    echo "%[2]s: not the suite's; left alone"
  fi
fi
`, sysfs, d.Kernel, d.Attachment, dmNamePrefix)
	}
	b.WriteString("exit $fail\n")
	return b.String()
}

// RemoveSuiteDM removes the provider's device-mapper devices that a run
// left (removeDMScript). It runs before the krbd mappings under them are
// unmapped, and does nothing when there are none.
func RemoveSuiteDM(ctx context.Context, e *Env, n *Nix) error {
	devs, err := ListDMDevices("/sys")
	if err != nil || len(devs) == 0 {
		return err
	}
	out, err := hostkit(ctx, e, n, removeDMScript("/sys", devs))
	if err != nil {
		return err
	}
	if devs, err = ListDMDevices("/sys"); err == nil && len(devs) > 0 {
		err = fmt.Errorf("%d device-mapper devices of provider-ceph are still there: %+v: %s", len(devs), devs, strings.TrimSpace(out))
	}
	return err
}
