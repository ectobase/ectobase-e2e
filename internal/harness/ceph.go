// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

package harness

import (
	"context"
	"encoding/binary"
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"
	"time"
)

// CephIP is the Ceph container's address in the kind network's subnet:
// its last address less cephIPOffset (a.b.254.211 in a /16), far above
// Docker's allocations, which start at the bottom, and outside
// a.b.255.200–250, the range kind's MetalLB guide hands to MetalLB (a
// load balancer set up next to the suite must not take it). The subnet
// needs at least 512 addresses. It must be fixed: the monitor's address
// goes into the monmap at bootstrap.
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
	if bits-ones < 9 {
		return "", fmt.Errorf("the subnet %s is too small for a fixed address (at least a /23)", subnet)
	}
	last := binary.BigEndian.Uint32(ip) | ^binary.BigEndian.Uint32(net.IP(n.Mask).To4())
	v := last - cephIPOffset
	return net.IPv4(byte(v>>24), byte(v>>16), byte(v>>8), byte(v)).String(), nil
}

// cephIPOffset is CephIP's distance from the subnet's last address.
const cephIPOffset = 300

// CephConf and CephKeyring are the provider's client files in the state
// directory: the cluster's ceph.conf and client.ectobase's keyring.
func (e *Env) CephConf() string    { return e.Path("ceph", "ceph.conf") }
func (e *Env) CephKeyring() string { return e.Path("ceph", "keyring") }

// StartCeph runs provider-ceph's single-node Ceph (one monitor, one OSD on
// a sparse file, the pool ectobase) on the kind network at CephIP, waits
// until it is ready, lets the monitors take aes keys (cephAESArgs), and
// creates the provider's user client.ectobase with
// the caps that https://ceph.ectobase.dev/install/ceph/#user names. It reads the files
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
	// The bootstrap ends the container when it fails: then there is
	// nothing to wait for.
	if err := Wait(ctx, 3*time.Minute, 2*time.Second, "the Ceph container's cluster", func(ctx context.Context) (bool, error) {
		if err := checkRunning(ctx, CephContainer); err != nil {
			return false, err
		}
		_, err := Run(ctx, "docker", "exec", CephContainer, "test", "-e", "/out/ready")
		return err == nil, nil
	}); err != nil {
		return withContainerLog(ctx, CephContainer, err)
	}
	for _, args := range cephAESArgs() {
		if _, err := Ceph(ctx, args...); err != nil {
			return err
		}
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
	if err := checkKeyring(keyring); err != nil {
		return err
	}
	if err := os.MkdirAll(e.Path("ceph"), 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(e.CephConf(), []byte(conf), 0o600); err != nil {
		return err
	}
	return os.WriteFile(e.CephKeyring(), []byte(keyring), 0o600)
}

// cephAESArgs are the ceph commands that let the monitors take aes keys
// besides aes256k, for the volumeprovider's --attachment-key-type=aes:
// Ceph 20 makes aes256k keys, which this host's kernel (6.12) cannot map
// (https://ceph.ectobase.dev/install/ceph/#keys).
// The preferred and service ciphers stay aes256k. Allowing an insecure
// type also allows creating its keys, but only from the monitors' next
// health check; setting mon_auth_allow_insecure_key skips that wait.
func cephAESArgs() [][]string {
	return [][]string{
		{"mon", "set", "auth_allowed_ciphers", "aes256k,aes"},
		{"config", "set", "mon", "mon_auth_allow_insecure_key", "true"},
	}
}

// Ceph runs the ceph CLI as client.admin in the Ceph container.
func Ceph(ctx context.Context, args ...string) (string, error) {
	return Run(ctx, "docker", append([]string{"exec", CephContainer, "ceph", "-c", "/out/ceph.conf", "-k", "/out/ceph.client.admin.keyring"}, args...)...)
}

// RBD runs the rbd CLI as client.admin in the Ceph container.
func RBD(ctx context.Context, args ...string) (string, error) {
	return Run(ctx, "docker", append([]string{"exec", CephContainer, "rbd", "-c", "/out/ceph.conf", "-k", "/out/ceph.client.admin.keyring"}, args...)...)
}

// checkRunning fails with a StopWaiting error when the container name is
// no longer running: a readiness wait on it can end at once.
func checkRunning(ctx context.Context, name string) error {
	state, err := Run(ctx, "docker", "inspect", "--format", "{{.State.Running}} {{.State.ExitCode}}", name)
	if err != nil {
		return err
	}
	return containerStopped(state)
}

// containerStopped is checkRunning's verdict on docker inspect's state:
// nil while the container runs, a StopWaiting error once it stopped.
func containerStopped(state string) error {
	exited, err := containerExited(state)
	if err != nil {
		return err
	}
	if exited {
		return StopWaiting(fmt.Errorf("the container is not running (running, exit code: %s)", strings.TrimSpace(state)))
	}
	return nil
}

// withContainerLog adds the end of the container name's log to err (a
// readiness wait that failed), without credentials: CI shows it.
func withContainerLog(ctx context.Context, name string, err error) error {
	logs, logsErr := containerLog(ctx, name, 100)
	return fmt.Errorf("%w\nits log:\n%s%s", err, withoutCredentials(logs), errText(logsErr))
}

// containerLog returns the last lines of the container name's log, its
// standard error included. The container may have stopped.
func containerLog(ctx context.Context, name string, lines int) (string, error) {
	return Run(ctx, "sh", "-c", `docker logs --tail "$1" "$0" 2>&1`, name, strconv.Itoa(lines))
}

// containerExited reads docker inspect's "{{.State.Running}}
// {{.State.ExitCode}}" and reports whether the container stopped.
func containerExited(state string) (bool, error) {
	f := strings.Fields(state)
	if len(f) != 2 || (f[0] != "true" && f[0] != "false") {
		return false, fmt.Errorf("unexpected container state %q", state)
	}
	return f[0] == "false", nil
}

// checkKeyring checks that auth get-or-create returned client.ectobase's
// keyring. Its error never quotes the output: it holds the key.
func checkKeyring(keyring string) error {
	if !strings.Contains(keyring, "[client."+CephUser+"]") {
		return fmt.Errorf("auth get-or-create returned no [client.%s] section (%d bytes of output, not shown: it may hold a key)", CephUser, len(keyring))
	}
	return nil
}
