// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

//go:build e2e

package e2e

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ectobase/ectobase-e2e/internal/harness"
)

// central is where central's runtime.ectobase.dev objects are, for the
// helpers that take a cell (harness.RuntimeKubectl): no cell.
var central *harness.Cell

const (
	ns = harness.TenantNamespace
	// vmA is the Machine the scenarios move; vmB its peer, which pings it.
	vmA = "vm-a"
	vmB = "vm-b"
	// network is the tenant's evpn Network; iface every Machine's interface.
	network = "e2e-net"
	iface   = "net0"
)

// s carries what one scenario leaves the next.
var s struct {
	// ipA and macA are vm-a's address and MAC, which every epoch keeps;
	// ipB is vm-b's address.
	ipA, macA, ipB string
	// dataHash is the SHA-256 of what the latest write put into vm-a's
	// data area.
	dataHash string
}

func networkYAML() string {
	return fmt.Sprintf(`apiVersion: evpn.ectobase.dev/v1alpha1
kind: Network
metadata:
  namespace: %s
  name: %s
spec:
  cidr: 10.20.0.0/24
`, ns, network)
}

// volumeYAML is Machine name's boot volume, imported from the guest
// artifact with the tenant's pull Secret.
func volumeYAML(name string) string {
	return fmt.Sprintf(`apiVersion: storage.ectobase.dev/v1alpha1
kind: Volume
metadata:
  namespace: %s
  name: %s-root
spec:
  volumeClassRef: {name: %s}
  size: 1Gi
  source:
    image:
      reference: %s
      pullSecretRef: {name: e2e-registry}
`, ns, name, harness.VolumeClass, harness.GuestReference())
}

// machineYAML is Machine name, of the suite's MachineClass, booting from its
// boot volume, with one interface on the Network.
func machineYAML(name string) string { return machineYAMLWith(name, harness.NetworkClass) }

// machineYAMLWith is machineYAML with the interface of NetworkAttachmentClass
// class.
func machineYAMLWith(name, class string) string {
	return machineManifest(name, "", true, nic{class, evpnRef})
}

// nic is an interface of a Machine: its NetworkAttachmentClass and the
// network object it refers to (a YAML flow mapping).
type nic struct{ class, ref string }

// evpnRef refers to the tenant's evpn Network.
const evpnRef = "{apiGroup: evpn.ectobase.dev, kind: Network, name: " + network + "}"

// machineManifest is machineOfClass of the suite's MachineClass.
func machineManifest(name, cell string, boot bool, nics ...nic) string {
	return machineOfClass(harness.MachineClass, name, cell, boot, nics...)
}

// machineOfClass is Machine name, of MachineClass class: with boot, it boots
// from its boot volume, without, it has no disk; its interfaces are net0,
// net1, … as nics; with cell, it selects that cell only.
func machineOfClass(class, name, cell string, boot bool, nics ...nic) string {
	var b strings.Builder
	fmt.Fprintf(&b, `apiVersion: compute.ectobase.dev/v1alpha1
kind: Machine
metadata:
  namespace: %s
  name: %s
spec:
  power: "On"
  machineClassRef: {name: %s}
`, ns, name, class)
	if len(nics) > 0 {
		b.WriteString("  interfaces:\n")
	}
	for i, n := range nics {
		fmt.Fprintf(&b, "    - name: net%d\n      attachment:\n        className: %s\n        ref: %s\n", i, n.class, n.ref)
	}
	if boot {
		fmt.Fprintf(&b, "  volumes:\n    - name: root\n      volumeRef: {name: %s-root}\n", name)
	}
	if cell != "" {
		fmt.Fprintf(&b, "  cellSelector:\n    matchLabels:\n      %s: %s\n", harness.CellNameLabel, cell)
	}
	return b.String()
}

// kubectl runs kubectl against the cluster: central, and the cells' pods.
func kubectl(t *testing.T, args ...string) string {
	t.Helper()
	out, err := env.Kubectl(ctx, args...)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// apply applies manifest in central.
func apply(t *testing.T, manifest string) {
	t.Helper()
	if err := env.Apply(ctx, []byte(manifest)); err != nil {
		t.Fatal(err)
	}
}

// patch merge-patches Machine name (a null value removes a field).
func patch(t *testing.T, name string, body map[string]any) {
	t.Helper()
	b, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	kubectl(t, "-n", ns, "patch", harness.ResMachine, name, "--type", "merge", "-p", string(b))
}

// eventually polls cond every 3 s until it reports done, and fails the
// test after timeout with cond's last state and error.
func eventually(t *testing.T, timeout time.Duration, what string, cond func() (bool, string, error)) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	var state string
	var last error
	for {
		done, st, err := cond()
		if err == nil && done {
			return
		}
		if st != "" {
			state = st
		}
		if err != nil {
			last = err
		}
		if ctx.Err() != nil {
			t.Fatalf("stopped waiting for %s: %v (an interrupt, or E2E_TIMEOUT passed); last state: %s; last error: %v", what, context.Cause(ctx), state, last)
		}
		if time.Now().After(deadline) {
			t.Fatalf("waited %v for %s; last state: %s; last error: %v", timeout, what, state, last)
		}
		time.Sleep(3 * time.Second)
	}
}

func statusOf(m harness.Machine) string {
	b, _ := json.Marshal(m.Status)
	return string(b)
}

func machine(t *testing.T, name string) harness.Machine {
	t.Helper()
	m, err := env.Machine(ctx, ns, name)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// waitMachine waits until cond accepts Machine name; an error from cond
// fails the test at once.
func waitMachine(t *testing.T, name string, timeout time.Duration, what string, cond func(harness.Machine) (bool, error)) harness.Machine {
	t.Helper()
	var m harness.Machine
	eventually(t, timeout, what, func() (bool, string, error) {
		got, err := env.Machine(ctx, ns, name)
		if err != nil {
			return false, "", err
		}
		m = got
		done, ferr := cond(m)
		if ferr != nil {
			t.Fatalf("%s: %v; the Machine's status: %s", what, ferr, statusOf(m))
		}
		return done, statusOf(m), nil
	})
	return m
}

// running accepts a Running Machine on one of hosts (any host when none).
func running(hosts ...string) func(harness.Machine) (bool, error) {
	return func(m harness.Machine) (bool, error) {
		return m.Status.State == "Running" && m.Status.Host != "" && (len(hosts) == 0 || slices.Contains(hosts, m.Status.Host)), nil
	}
}

// waitMigrated waits until Machine name's migration away from epoch from
// succeeded and it runs on one of hosts; a migration that rolled back or
// is blocked fails at once.
func waitMigrated(t *testing.T, name string, from int64, hosts ...string) harness.Machine {
	t.Helper()
	return waitMachine(t, name, 15*time.Minute, fmt.Sprintf("%s to migrate from epoch %d to %v", name, from, hosts), func(m harness.Machine) (bool, error) {
		c := harness.ConditionOf(m.Status.Conditions, "Migration")
		active := m.Status.Migration != nil && m.Status.Migration.Phase != ""
		if c != nil && !active && m.Status.Epoch == from && (c.Reason == "RolledBack" || c.Reason == "Blocked") {
			return false, fmt.Errorf("the migration %s: %s", c.Reason, c.Message)
		}
		ok, _ := running(hosts...)(m)
		return ok && !active && m.Status.Epoch > from && c != nil && c.Status == "True" && c.Reason == "Succeeded", nil
	})
}

// waitRecovered waits until Machine name moved past epoch from by a
// recovery and runs on one of hosts.
func waitRecovered(t *testing.T, name string, from int64, hosts ...string) harness.Machine {
	t.Helper()
	return waitMachine(t, name, 15*time.Minute, fmt.Sprintf("%s to recover from epoch %d onto %v", name, from, hosts), func(m harness.Machine) (bool, error) {
		ok, _ := running(hosts...)(m)
		return ok && m.Status.Epoch > from && harness.IsTrue(m.Status.Conditions, "Recovery"), nil
	})
}

// requestMigration asks for Machine name's migration away from epoch,
// with mode and the optional host and cell hints (a hint left empty is
// removed).
func requestMigration(t *testing.T, name string, epoch int64, mode, host, cell string) {
	t.Helper()
	ann := map[string]any{
		"compute.ectobase.dev/migrate":      strconv.FormatInt(epoch, 10),
		"compute.ectobase.dev/migrate-mode": mode,
		"compute.ectobase.dev/migrate-host": nil,
		"compute.ectobase.dev/migrate-cell": nil,
	}
	if host != "" {
		ann["compute.ectobase.dev/migrate-host"] = host
	}
	if cell != "" {
		ann["compute.ectobase.dev/migrate-cell"] = cell
	}
	patch(t, name, map[string]any{"metadata": map[string]any{"annotations": ann}})
}

// moveToCell moves Machine name away from epoch to cell c, the only one that its
// selector allows from then on, and there to host unless it is "". The selector
// decides, and not the migrate-cell hint, which only says which cell to prefer.
func moveToCell(t *testing.T, name string, epoch int64, mode string, c *harness.Cell, host string) {
	t.Helper()
	patch(t, name, map[string]any{"spec": map[string]any{"cellSelector": map[string]any{"matchLabels": map[string]any{harness.CellNameLabel: c.Name}}}})
	requestMigration(t, name, epoch, mode, host, "")
}

func setPower(t *testing.T, name, power string) {
	t.Helper()
	patch(t, name, map[string]any{"spec": map[string]any{"power": power}})
}

// guest is Machine name's current instance, once it has one.
func guest(t *testing.T, name string) harness.Guest {
	t.Helper()
	var g harness.Guest
	eventually(t, 2*time.Minute, name+"'s instance", func() (bool, string, error) {
		got, err := env.GuestOf(ctx, ns, name)
		if err != nil {
			return false, "", err
		}
		g = got
		return true, "", nil
	})
	return g
}

// runRC runs script on g's console and returns its output and status.
func runRC(t *testing.T, g harness.Guest, script string, timeout time.Duration) (string, int) {
	t.Helper()
	out, rc, err := env.Console(ctx, g, script, timeout)
	if err != nil {
		t.Fatalf("the console of %s (epoch %d) on %s: %v\n%s", g.ID, g.Epoch, g.Node, err, out)
	}
	return out, rc
}

// run runs script on g's console and fails unless it exits 0.
func run(t *testing.T, g harness.Guest, script string, timeout time.Duration) string {
	t.Helper()
	out, rc := runRC(t, g, script, timeout)
	if rc != 0 {
		t.Fatalf("on the console of %s on %s, %q exited %d:\n%s", g.ID, g.Node, script, rc, out)
	}
	return out
}

// address waits for g's DHCP address and returns it with g's MAC.
func address(t *testing.T, g harness.Guest) (ip, mac string) {
	t.Helper()
	eventually(t, 3*time.Minute, "the DHCP address of "+g.ID, func() (bool, string, error) {
		out, rc, err := env.Console(ctx, g, "ip -4 -o addr show dev eth0; cat /sys/class/net/eth0/address", time.Minute)
		if err != nil {
			return false, "", err
		}
		if rc != 0 {
			return false, out, nil
		}
		var ok bool
		ip, mac, ok = harness.GuestAddress(out)
		return ok, out, nil
	})
	return ip, mac
}

// ping waits until at least 3 of 5 pings from g to ip are answered (the
// fabric's routes may take a moment after a guest comes up).
func ping(t *testing.T, from harness.Guest, ip string) {
	t.Helper()
	eventually(t, 2*time.Minute, "pings from "+from.ID+" to "+ip, func() (bool, string, error) {
		out, _, err := env.Console(ctx, from, "ping -c 5 -w 20 "+ip, time.Minute)
		if err != nil {
			return false, "", err
		}
		tx, rx, ok := harness.PingCount(out)
		return ok && tx == 5 && rx >= 3, out, nil
	})
}

// writeData writes new random data into g's data area and returns its hash.
func writeData(t *testing.T, g harness.Guest) string {
	t.Helper()
	out := run(t, g, harness.WriteDataScript, 2*time.Minute)
	h, ok := harness.SHA256Of(out)
	if !ok {
		t.Fatalf("writing the data area: %q", out)
	}
	return h
}

// readData returns the hash of g's data area.
func readData(t *testing.T, g harness.Guest) string {
	t.Helper()
	out := run(t, g, harness.ReadDataScript, 2*time.Minute)
	h, ok := harness.SHA256Of(out)
	if !ok {
		t.Fatalf("reading the data area: %q", out)
	}
	return h
}

// bootID is the guest kernel's boot id: a new one each boot.
func bootID(t *testing.T, g harness.Guest) string {
	t.Helper()
	out := strings.TrimSpace(run(t, g, "cat /proc/sys/kernel/random/boot_id", time.Minute))
	if len(out) != 36 {
		t.Fatalf("the boot id of %s: %q", g.ID, out)
	}
	return out
}

// cellHosts are the hosts of cell ("cell-a"); none fails the test, so that
// a misspelt cell cannot make a placement check vacuous (running with no
// hosts accepts any).
func cellHosts(t *testing.T, cell string) []string {
	t.Helper()
	c := harness.CellNamed(cell)
	if c == nil || len(c.Hosts) == 0 {
		t.Fatalf("cell %q has no hosts", cell)
	}
	return c.Hosts
}

// otherCellAHost is cell-a's host that is not h.
func otherCellAHost(t *testing.T, h string) string {
	t.Helper()
	for _, w := range cellHosts(t, "cell-a") {
		if w != h {
			return w
		}
	}
	t.Fatalf("cell-a has no host but %s", h)
	return ""
}

// vmUnits are the running VM and relay units on node, of instance id (all
// with id ""). Failed units of killed VMs are not running VMs.
func vmUnits(t *testing.T, node, id string) []string {
	t.Helper()
	out, err := harness.Run(ctx, "docker", "exec", node, "systemctl", "list-units", "--plain", "--no-legend",
		"--state=active,activating,deactivating", "ectobase-vm-"+id+"*")
	if err != nil {
		t.Fatal(err)
	}
	var units []string
	for _, l := range strings.Split(strings.TrimSpace(out), "\n") {
		if f := strings.Fields(l); len(f) > 0 {
			units = append(units, f[0])
		}
	}
	return units
}

// vmRun identifies the run of g's VM unit: it is another one once the VM was started again,
// also for a VM without a disk, whose guest cannot be asked.
func vmRun(t *testing.T, g harness.Guest) string {
	t.Helper()
	out, err := harness.Run(ctx, "docker", "exec", g.Node, "systemctl", "show", "-p", "InvocationID", "--value", vmUnit(g.ID))
	if err != nil {
		t.Fatal(err)
	}
	run := strings.TrimSpace(out)
	if run == "" {
		t.Fatalf("%s runs no VM unit of instance %s", g.Node, g.ID)
	}
	return run
}

// taps are the network agents' taps on node.
func taps(t *testing.T, node string) []string {
	t.Helper()
	out, err := harness.Run(ctx, "docker", "exec", node, "ip", "-o", "link", "show")
	if err != nil {
		t.Fatal(err)
	}
	var out2 []string
	for _, l := range harness.ParseLinkNames(out) {
		if harness.IsEctobaseTap(l) {
			out2 = append(out2, l)
		}
	}
	return out2
}

// waitMappings waits until the host has n krbd mappings of the suite's
// pool (each running VM has its boot volume mapped once).
func waitMappings(t *testing.T, n int) {
	t.Helper()
	eventually(t, 5*time.Minute, fmt.Sprintf("%d krbd mappings of pool %s", n, harness.CephPool), func() (bool, string, error) {
		ms, err := harness.ListRBDMappings("/sys")
		if err != nil {
			return false, "", err
		}
		suite := harness.SuiteMappings(ms)
		return len(suite) == n, fmt.Sprintf("%+v", suite), nil
	})
}

// noMappingsOf fails unless node holds no krbd mapping of the suite's pool.
func noMappingsOf(t *testing.T, node string) {
	t.Helper()
	ms, err := mappingsOn(node)
	if err != nil {
		t.Fatal(err)
	}
	if len(ms) > 0 {
		t.Errorf("%s still maps %+v", node, ms)
	}
}

// leaseOf is the NetworkLease of Machine uid's interface.
func leaseOf(t *testing.T, uid string) harness.NetworkLease {
	t.Helper()
	var leases harness.List[harness.NetworkLease]
	if err := env.Get(ctx, &leases, "-n", ns, harness.ResNetworkLease); err != nil {
		t.Fatal(err)
	}
	for _, l := range leases.Items {
		if l.Spec.MachineID == uid && l.Spec.Interface == iface {
			return l
		}
	}
	t.Fatalf("no NetworkLease for machine %s's %s among %d", uid, iface, len(leases.Items))
	return harness.NetworkLease{}
}

// dataVolumeYAML is an empty Volume (no source) of the suite's class.
func dataVolumeYAML(name string) string {
	return fmt.Sprintf(`apiVersion: storage.ectobase.dev/v1alpha1
kind: Volume
metadata:
  namespace: %s
  name: %s
spec:
  volumeClassRef: {name: %s}
  size: 1Gi
`, ns, name, harness.VolumeClass)
}

// waitVolume waits until Volume name is Available and returns it; a
// Failed one fails the test at once.
func waitVolume(t *testing.T, name string) harness.Volume {
	t.Helper()
	var vol harness.Volume
	eventually(t, 10*time.Minute, "the Volume "+name+" to be Available", func() (bool, string, error) {
		if err := env.Get(ctx, &vol, "-n", ns, harness.ResVolume, name); err != nil {
			return false, "", err
		}
		if vol.Status.Phase == "Failed" {
			t.Fatalf("the Volume %s failed: %+v", name, vol.Status.Conditions)
		}
		return vol.Status.Phase == "Available", fmt.Sprintf("%+v", vol.Status), nil
	})
	return vol
}

// deleteVolume deletes Volume name and waits until it is gone.
func deleteVolume(t *testing.T, name string) {
	t.Helper()
	kubectl(t, "-n", ns, "delete", harness.ResVolume, name, "--wait=false")
	volumeGone(t, name)
}

// volumeGone waits until Volume name is gone.
func volumeGone(t *testing.T, name string) {
	t.Helper()
	eventually(t, 5*time.Minute, "the Volume "+name+" to be gone", func() (bool, string, error) {
		_, err := env.Kubectl(ctx, "-n", ns, "get", harness.ResVolume, name, "-o", "name")
		if harness.IsNotFound(err) {
			return true, "", nil
		}
		return false, "still there", err
	})
}

// setVolumes sets Machine name's volumes: its boot volume, then the Volume
// data when data is not empty. A merge patch replaces the whole list.
func setVolumes(t *testing.T, name, data string) {
	t.Helper()
	vols := []map[string]any{{"name": "root", "volumeRef": map[string]any{"name": name + "-root"}}}
	if data != "" {
		vols = append(vols, map[string]any{"name": "data", "volumeRef": map[string]any{"name": data}})
	}
	patch(t, name, map[string]any{"spec": map[string]any{"volumes": vols}})
}

// grant is a runtime.ectobase.dev grant, as far as the suite reads it.
type grant struct {
	Metadata harness.Meta `json:"metadata"`
	Spec     struct {
		InstanceUID   string                 `json:"instanceUID"`
		Epoch         int64                  `json:"epoch"`
		AssignmentRef *harness.AssignmentRef `json:"assignmentRef"`
	} `json:"spec"`
	Status struct {
		Phase      string              `json:"phase"`
		Conditions []harness.Condition `json:"conditions"`
	} `json:"status"`
}

// grantsOf lists the VolumeAttachments in cell c (central when nil) that
// match selector, leaving out those being deleted.
func grantsOf(c *harness.Cell, selector string) ([]grant, error) {
	var l harness.List[grant]
	if err := env.RuntimeGet(ctx, c, &l, "-n", ns, harness.ResVolumeAttachment, "-l", selector); err != nil {
		return nil, err
	}
	var live []grant
	for _, g := range l.Items {
		if g.Metadata.DeletionTimestamp == "" {
			live = append(live, g)
		}
	}
	return live, nil
}

// readyGrant waits until Volume vol has exactly one live VolumeAttachment
// in central and it is Ready, and returns its UID: the attachment id, which
// its cephx users are named by (userOf).
func readyGrant(t *testing.T, vol string) string {
	t.Helper()
	var v harness.Volume
	if err := env.Get(ctx, &v, "-n", ns, harness.ResVolume, vol); err != nil {
		t.Fatal(err)
	}
	var uid string
	eventually(t, 5*time.Minute, "the VolumeAttachment of "+vol+" to be Ready", func() (bool, string, error) {
		gs, err := grantsOf(central, "storage.ectobase.dev/volume-uid="+v.Metadata.UID)
		if err != nil {
			return false, "", err
		}
		if len(gs) != 1 || gs[0].Status.Phase != "Ready" {
			return false, fmt.Sprintf("%+v", gs), nil
		}
		uid = gs[0].Metadata.UID
		return true, "", nil
	})
	return uid
}

// attachmentOf waits until g's grant of Volume vol is Ready, and returns its
// attachment id: readyGrant's, or, of a run that is its cell's own, the UID of
// central's grant and the run's epoch (core's BackendAttachmentID).
func attachmentOf(t *testing.T, vol string, g harness.Guest) string {
	t.Helper()
	if g.Cell == nil {
		return readyGrant(t, vol)
	}
	var v harness.Volume
	if err := env.Get(ctx, &v, "-n", ns, harness.ResVolume, vol); err != nil {
		t.Fatal(err)
	}
	var id string
	eventually(t, 5*time.Minute, fmt.Sprintf("the VolumeAttachment of %s for the run of epoch %d in %s to be Ready", vol, g.Epoch, g.Cell.Name), func() (bool, string, error) {
		gs, err := grantsOf(g.Cell, "storage.ectobase.dev/volume-uid="+v.Metadata.UID)
		if err != nil {
			return false, "", err
		}
		for _, a := range gs {
			if a.Spec.AssignmentRef != nil && a.Spec.InstanceUID == g.ID && a.Status.Phase == "Ready" {
				id = fmt.Sprintf("%s.%d", a.Spec.AssignmentRef.GrantUID, a.Spec.Epoch)
				return true, "", nil
			}
		}
		return false, fmt.Sprintf("%+v", gs), nil
	})
	return id
}

// grantGone waits until central has no live VolumeAttachment of Volume vol
// and cell has no copy of the grant uid.
func grantGone(t *testing.T, vol, uid string, cell *harness.Cell) {
	t.Helper()
	var v harness.Volume
	if err := env.Get(ctx, &v, "-n", ns, harness.ResVolume, vol); err != nil {
		t.Fatal(err)
	}
	eventually(t, 5*time.Minute, fmt.Sprintf("the grant %s of %s to be gone in central and %s", uid, vol, cell), func() (bool, string, error) {
		c, err := grantsOf(central, "storage.ectobase.dev/volume-uid="+v.Metadata.UID)
		if err != nil {
			return false, "", err
		}
		p, err := grantsOf(cell, "runtime.ectobase.dev/central-uid="+uid)
		if err != nil {
			return false, "", err
		}
		return len(c) == 0 && len(p) == 0, fmt.Sprintf("central %+v, %s %+v", c, cell, p), nil
	})
}

// fenceRecordClaim is the Ceph provider's claim of its fence record's home:
// a cephx entity with no key anyone uses and a cap that grants nothing. It
// is cluster-wide and outlives every volume and pool by design, so it is no
// leak.
const fenceRecordClaim = "client.ectobase-fence-record"

// userOf reports whether the cephx user (without "client.") is one of
// attachment att's: each host binding of a grant has its own,
// ecto-<attachment id>.<serial>.
func userOf(user, att string) bool { return strings.HasPrefix(user, "ecto-"+att+".") }

// ectoUsers are Ceph's client.ecto* users: one per authorized host binding
// of an attachment (userOf), and the import users of volumes being
// imported (client.ectoimport.<volume id>.<attempt>). The provider's own
// user, client.ectobase (harness.CephUser), is not among them, and neither
// is client.ectobase-fence-record (fenceRecordClaim).
func ectoUsers() ([]string, error) {
	out, err := harness.Ceph(ctx, "auth", "ls", "--format", "json")
	if err != nil {
		return nil, err
	}
	var auth struct {
		AuthDump []struct {
			Entity string `json:"entity"`
		} `json:"auth_dump"`
	}
	if err := json.Unmarshal([]byte(out), &auth); err != nil {
		return nil, err
	}
	var users []string
	for _, a := range auth.AuthDump {
		if strings.HasPrefix(a.Entity, "client.ecto") && a.Entity != "client."+harness.CephUser && a.Entity != fenceRecordClaim {
			users = append(users, a.Entity)
		}
	}
	return users, nil
}

// waitUser waits until Ceph has (want) or has not (!want) a user of
// attachment att.
func waitUser(t *testing.T, att string, want bool) {
	t.Helper()
	eventually(t, 5*time.Minute, fmt.Sprintf("a Ceph user of the attachment %s to exist: %v", att, want), func() (bool, string, error) {
		users, err := ectoUsers()
		if err != nil {
			return false, "", err
		}
		has := slices.ContainsFunc(users, func(u string) bool { return userOf(strings.TrimPrefix(u, "client."), att) })
		return has == want, fmt.Sprint(users), nil
	})
}

// mappingsOn are node's krbd mappings of the suite's pool: those that its
// volumeplugin made (harness.PluginClients).
func mappingsOn(node string) ([]harness.RBDMapping, error) {
	ms, err := harness.ListRBDMappings("/sys")
	if err != nil {
		return nil, err
	}
	clients, err := harness.PluginClients(ctx, node)
	return slices.DeleteFunc(harness.SuiteMappings(ms), func(m harness.RBDMapping) bool { return !slices.Contains(clients, m.ClientAddr) }), err
}

// mappedOn reports whether m is one of node's mappings.
func mappedOn(t *testing.T, node string, m harness.RBDMapping) bool {
	t.Helper()
	ms, err := mappingsOn(node)
	if err != nil {
		t.Fatal(err)
	}
	return slices.Contains(ms, m)
}

// waitMappingsOn waits until node has n krbd mappings of the suite's pool.
func waitMappingsOn(t *testing.T, node string, n int) {
	t.Helper()
	eventually(t, 5*time.Minute, fmt.Sprintf("%d krbd mappings on %s", n, node), func() (bool, string, error) {
		ms, err := mappingsOn(node)
		return err == nil && len(ms) == n, fmt.Sprintf("%+v", ms), err
	})
}

// vdisk is one of a guest's virtio disks: its name (vda, vdb, …) and
// whether it is read-only. The boot volume is vda; the runtime's read-only
// config drive comes after all the volumes the machine was created with.
type vdisk struct {
	Name     string
	ReadOnly bool
}

// disksOf lists g's virtio disks.
func disksOf(g harness.Guest) ([]vdisk, string, error) {
	out, rc, err := env.Console(ctx, g, `for d in /sys/block/vd*; do echo "${d##*/} $(cat "$d/ro")"; done`, time.Minute)
	if err != nil {
		return nil, out, err
	}
	if rc != 0 {
		return nil, out, fmt.Errorf("listing the disks of %s exited %d", g.ID, rc)
	}
	var ds []vdisk
	for line := range strings.Lines(out) {
		f := strings.Fields(line)
		if len(f) == 2 && strings.HasPrefix(f[0], "vd") && (f[1] == "0" || f[1] == "1") {
			ds = append(ds, vdisk{Name: f[0], ReadOnly: f[1] == "1"})
		}
	}
	if len(ds) == 0 {
		return nil, out, fmt.Errorf("%s lists no virtio disks", g.ID)
	}
	return ds, fmt.Sprintf("%+v", ds), nil
}

// disks lists g's virtio disks and fails the test if it cannot.
func disks(t *testing.T, g harness.Guest) []vdisk {
	t.Helper()
	ds, out, err := disksOf(g)
	if err != nil {
		t.Fatalf("the disks of %s: %v\n%s", g.ID, err, out)
	}
	return ds
}

// dataDisk is the device of g's one data volume: its only writable disk
// besides the boot volume vda. It fails the test unless g has exactly one.
func dataDisk(t *testing.T, g harness.Guest, ds []vdisk) string {
	t.Helper()
	var data []string
	for _, d := range ds {
		if d.Name != "vda" && !d.ReadOnly {
			data = append(data, d.Name)
		}
	}
	if len(data) != 1 {
		t.Fatalf("%s has %d writable disks besides vda, want 1: %+v", g.ID, len(data), ds)
	}
	return "/dev/" + data[0]
}

// writeReadDevice writes 4 MiB of random data to the start of g's device
// dev and fails unless the same data reads back (both with O_DIRECT).
func writeReadDevice(t *testing.T, g harness.Guest, dev string) {
	t.Helper()
	out := run(t, g, fmt.Sprintf(`dd if=/dev/urandom of=/tmp/dev.blk bs=1M count=4 2>/dev/null && dd if=/tmp/dev.blk of=%[1]s bs=1M count=4 oflag=direct conv=notrunc 2>/dev/null && dd if=%[1]s of=/tmp/dev.rd bs=1M count=4 iflag=direct 2>/dev/null && sha256sum /tmp/dev.blk /tmp/dev.rd`, dev), 2*time.Minute)
	f := strings.Fields(out)
	if len(f) != 4 || f[0] != f[2] {
		t.Fatalf("what was written to %s on %s does not read back: %q", dev, g.ID, out)
	}
}

// record writes v as JSON to artifacts/record/<name>: the Stage 0 record's
// observations (spec §8), which Task 23 copies into the spec. A failure to
// write is an error, not fatal: it must not end a scenario.
func record(t *testing.T, name string, v any) {
	t.Helper()
	dir := filepath.Join(env.Repo, "artifacts", "record")
	b, err := json.MarshalIndent(v, "", "  ")
	if err == nil {
		err = os.MkdirAll(dir, 0o755)
	}
	if err == nil {
		err = os.WriteFile(filepath.Join(dir, name), append(b, '\n'), 0o644)
	}
	if err != nil {
		t.Errorf("recording %s: %v", name, err)
		return
	}
	t.Logf("recorded %s: %s", filepath.Join(dir, name), b)
}

// asHost runs kubectl against host's cell with host's own certificate,
// as its computelet would.
func asHost(host string, args ...string) (string, error) {
	return harness.Run(ctx, "kubectl", append([]string{"--kubeconfig", env.HypervisorKubeconfig(host)}, args...)...)
}

// refused fails unless err is kubectl's answer from the server with reason
// (Forbidden, NotFound): what a host's certificate must get.
func refused(t *testing.T, err error, reason, what string) {
	t.Helper()
	if err == nil {
		t.Fatalf("%s succeeded; want %s", what, reason)
	}
	if s := harness.Stderr(err); !strings.Contains(s, "Error from server ("+reason+")") {
		t.Fatalf("%s: %v; want %s", what, err, reason)
	}
}

// cellOf is the cell of host; a node that is no cell's host fails the
// test, so that a check meant for a cell never falls back to central.
func cellOf(t *testing.T, host string) *harness.Cell {
	t.Helper()
	c := harness.CellOf(host)
	if c == nil {
		t.Fatalf("%q is no cell's host", host)
	}
	return c
}

// hostIsEmpty waits until node runs no VM or relay unit and has no tap.
func hostIsEmpty(t *testing.T, node string) {
	t.Helper()
	eventually(t, 5*time.Minute, node+" to have no VM, relay or tap left", func() (bool, string, error) {
		units, ts := vmUnits(t, node, ""), taps(t, node)
		return len(units) == 0 && len(ts) == 0, fmt.Sprintf("units %v, taps %v", units, ts), nil
	})
}

// instanceGone waits until node runs no unit of instance id.
func instanceGone(t *testing.T, node, id string, timeout time.Duration) {
	t.Helper()
	eventually(t, timeout, fmt.Sprintf("the units of instance %s on %s to go", id, node), func() (bool, string, error) {
		units := vmUnits(t, node, id)
		return len(units) == 0, fmt.Sprint(units), nil
	})
}

// colocate moves vm-a offline onto vm-b's host, unless it already runs
// there: the drain and the offline migration start from both on one cell-a
// host. vm-a keeps its IP, MAC and data.
func colocate(t *testing.T) {
	t.Helper()
	a, b := machine(t, vmA), machine(t, vmB)
	if a.Status.Host == b.Status.Host {
		return
	}
	old := guest(t, vmA)
	requestMigration(t, vmA, a.Status.Epoch, "Offline", b.Status.Host, "")
	m := waitMigrated(t, vmA, a.Status.Epoch, b.Status.Host)
	if m.Status.Epoch != a.Status.Epoch+1 {
		t.Errorf("vm-a went from epoch %d to %d; an offline migration takes one", a.Status.Epoch, m.Status.Epoch)
	}
	g := guest(t, vmA)
	if ip, mac := address(t, g); ip != s.ipA || mac != s.macA {
		t.Errorf("on %s vm-a has %s and %s, want %s and %s", b.Status.Host, ip, mac, s.ipA, s.macA)
	}
	if got := readData(t, g); got != s.dataHash {
		t.Errorf("on %s vm-a's data area hashes to %s, want %s", b.Status.Host, got, s.dataHash)
	}
	instanceGone(t, a.Status.Host, old.ID, 5*time.Minute)
	hostIsEmpty(t, a.Status.Host)
	noMappingsOf(t, a.Status.Host)
}
