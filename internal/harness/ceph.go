// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package harness

import (
	"context"
	"encoding/binary"
	"fmt"
	"net"
	"os"
	"strings"
	"time"
)

// CephIP is the Ceph container's address in the kind network's subnet:
// its last address less 55 (a.b.255.200 in a /16, a.b.c.200 in a /24),
// far above Docker's allocations, which start at the bottom. It must be
// fixed: the monitor's address goes into the monmap at bootstrap.
func CephIP(subnet string) (string, error) {
	_, n, err := net.ParseCIDR(subnet)
	if err != nil {
		return "", err
	}
	ip := n.IP.To4()
	if ip == nil {
		return "", fmt.Errorf("%s is not an IPv4 subnet", subnet)
	}
	ones, bits := n.Mask.Size()
	if bits-ones < 8 {
		return "", fmt.Errorf("the subnet %s is too small for a fixed address", subnet)
	}
	last := binary.BigEndian.Uint32(ip) | ^binary.BigEndian.Uint32(net.IP(n.Mask).To4())
	v := last - 55
	return net.IPv4(byte(v>>24), byte(v>>16), byte(v>>8), byte(v)).String(), nil
}

// CephConf and CephKeyring are the provider's client files in the state
// directory: the cluster's ceph.conf and client.ectobase's keyring.
func (e *Env) CephConf() string    { return e.Path("ceph", "ceph.conf") }
func (e *Env) CephKeyring() string { return e.Path("ceph", "keyring") }

// StartCeph runs provider-ceph's single-node Ceph (one monitor, one OSD on
// a sparse file, the pool ectobase) on the kind network at CephIP, waits
// until it is ready, and creates the provider's user client.ectobase with
// the caps provider-ceph's docs/operations.md names. It reads the files
// with docker exec: no bind mount, so no root-owned files on the host.
func StartCeph(ctx context.Context, e *Env, n *Nix) error {
	if err := ensureDockerImage(ctx, e, CephTestImage, false, func() error {
		script, err := n.Path(ctx, "ceph-test-image")
		if err != nil {
			return err
		}
		_, err = Run(ctx, "sh", "-c", `"$0" | docker load`, script)
		return err
	}); err != nil {
		return err
	}
	ip, err := CephIP(e.Subnet)
	if err != nil {
		return err
	}
	e.CephIP = ip
	if err := e.Save(); err != nil {
		return err
	}
	if _, err := Run(ctx, "docker", "run", "-d", "--name", CephContainer, "--label", ContainerLabel+"=1",
		"--network", KindNetwork, "--ip", ip, "-e", "MON_IP="+ip, "-e", "CEPH_POOL="+CephPool, CephTestImage); err != nil {
		return err
	}
	if err := Wait(ctx, 3*time.Minute, 2*time.Second, "the Ceph container's cluster", func(ctx context.Context) (bool, error) {
		_, err := Run(ctx, "docker", "exec", CephContainer, "test", "-e", "/out/ready")
		return err == nil, nil
	}); err != nil {
		logs, _ := Run(ctx, "docker", "logs", "--tail", "50", CephContainer)
		return fmt.Errorf("%w\nits log:\n%s", err, logs)
	}
	conf, err := Run(ctx, "docker", "exec", CephContainer, "cat", "/out/ceph.conf")
	if err != nil {
		return err
	}
	keyring, err := Ceph(ctx, "auth", "get-or-create", "client."+CephUser,
		"mon", "allow *", "osd", "profile rbd pool="+CephPool, "mgr", "profile rbd pool="+CephPool)
	if err != nil {
		return err
	}
	if !strings.Contains(keyring, "[client."+CephUser+"]") {
		return fmt.Errorf("auth get-or-create returned no keyring: %q", keyring)
	}
	if err := os.MkdirAll(e.Path("ceph"), 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(e.CephConf(), []byte(conf), 0o600); err != nil {
		return err
	}
	return os.WriteFile(e.CephKeyring(), []byte(keyring), 0o600)
}

// Ceph runs the ceph CLI as client.admin in the Ceph container.
func Ceph(ctx context.Context, args ...string) (string, error) {
	return Run(ctx, "docker", append([]string{"exec", CephContainer, "ceph", "-c", "/out/ceph.conf", "-k", "/out/ceph.client.admin.keyring"}, args...)...)
}

// RBD runs the rbd CLI as client.admin in the Ceph container.
func RBD(ctx context.Context, args ...string) (string, error) {
	return Run(ctx, "docker", append([]string{"exec", CephContainer, "rbd", "-c", "/out/ceph.conf", "-k", "/out/ceph.client.admin.keyring"}, args...)...)
}
