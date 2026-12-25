// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

//go:build e2e

package e2e

import (
	"fmt"
	"net"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ectobase/ectobase-e2e/internal/harness"
)

// testHostLoss (spec §4.4, revised by D13): vm-a's host loses its cell's
// API (the partition is verified to cut it and only it) while its VM, krbd
// and VXLAN traffic go on. The hostwatch marks the Host Lost; a HostLost
// Fence is enforced by evpn and ceph; vm-a recovers on vm-b's host at a new
// epoch with its IP and disk. The leftover VM on the lost host still runs
// (spec §4.4, §7 D13/D20):
//   - It reaches nobody: vm-b receives none of its echo requests, although it
//     has a static ARP entry for vm-b. A failed round trip would not show that
//     (cell spec §5, "no inferred exclusion"): vm-a's address answers on the
//     recovered side.
//   - It cannot write the disk: Ceph has the address of its volume's credential
//     on the blocklist, and nothing else of the host. Its O_DIRECT, fsync'd
//     write fails or hangs (D20), never succeeds, and never shows on the
//     recovered side.
//
// Once the partition heals, the host comes back by itself (hostReturns): its
// computelet removes the leftover, and nothing else.
// artifacts/record/host-loss.json records what the leftover could still do.
//
// A Machine on the hosts' bridge is on the lost host too (vmBr). Nothing can cut
// that host off the bridge, so the Machine waits for it and starts nowhere else
// (waitsForItsHost). Once the host is back, the same guest runs on. It has no disk, so the
// checks of mappings and of Ceph's blocklist are vm-a's and vm-b's alone, and it is
// deleted before the scenario ends.
func testHostLoss(t *testing.T) {
	a, b := machine(t, vmA), machine(t, vmB)
	lost, peer := a.Status.Host, b.Status.Host
	if lost == peer {
		t.Fatalf("vm-a and vm-b share %s; the offline migration keeps them apart", lost)
	}
	br := bridgeMachineOn(t, lost)
	brVM := guest(t, vmBr)
	brBoot := bootID(t, brVM)
	old := guest(t, vmA)
	oldAtt, oldMap := readyGrant(t, vmA+"-root"), onlyMapping(t, waitVolume(t, vmA+"-root").Metadata.UID)
	gB := guest(t, vmB)
	s.dataHash = writeData(t, old)
	generation := hostGeneration(t, lost)
	osdMap := osdMapNow(t)

	heal := partition(t, lost)
	partitionCutsOnlyTheCell(t, lost)
	eventually(t, 5*time.Minute, "the Host "+lost+" to be Lost", func() (bool, string, error) {
		var h harness.Host
		if err := env.CellGet(ctx, harness.CellA, &h, harness.ResHost, lost); err != nil {
			return false, "", err
		}
		return harness.IsTrue(h.Status.Conditions, "Lost"), fmt.Sprintf("%+v", h.Status.Conditions), nil
	})
	waitFence(t, fmt.Sprintf("%s.e%d", vmA, a.Status.Epoch), "HostLost", env.NodeIPs[lost])
	onlyBlocked(t, osdMap, oldMap, "the Fence of the lost host's vm-a")
	waitRecovered(t, vmA, a.Status.Epoch, peer)
	g := guest(t, vmA)
	if ip, mac := address(t, g); ip != s.ipA || mac != s.macA {
		t.Errorf("after the recovery vm-a has %s and %s, want %s and %s", ip, mac, s.ipA, s.macA)
	}
	if got := readData(t, g); got != s.dataHash {
		t.Errorf("after the recovery vm-a's data area hashes to %s, want %s", got, s.dataHash)
	}
	ping(t, gB, s.ipA)
	waitsForItsHost(t, br, brVM, g, gB)

	// The leftover: alive, unable to reach vm-b and to write the disk. The
	// record is written however the checks end.
	rec := &hostLossRecord{Lost: lost, Peer: peer, Fence: fmt.Sprintf("%s.e%d", vmA, a.Status.Epoch), BlockEntry: oldMap.BlockEntry(), LeftoverPingRC: -1, LeftoverEchosReachedPeer: -1}
	t.Cleanup(func() { record(t, "host-loss.json", rec) })
	run(t, old, "echo alive", time.Minute)
	leftoverIsCutOff(t, old, g, gB, lost, rec)
	leftoverWrite(t, old, g, lost, rec)
	waitsForItsHost(t, br, brVM, g, gB) // still, minutes later

	heal()
	eventually(t, time.Minute, lost+" to reach its cell-apiserver again", func() (bool, string, error) {
		out, err := cellLivez(lost)
		return err == nil, out, err
	})
	hostReturns(t, lost, generation)
	instanceGone(t, lost, old.ID, 5*time.Minute)
	waitMappings(t, 2)
	noMappingsOf(t, lost)
	rec.Obligations = obligationsLeft(t, oldAtt)

	// The host lets go of vm-a alone, which was recovered elsewhere. vm-br was not: its
	// guest runs on, and nothing starts it anew.
	waitMachine(t, vmBr, 5*time.Minute, vmBr+" to be in order once its host is back", func(m harness.Machine) (bool, error) {
		if m.Status.Epoch != br.Status.Epoch {
			return false, fmt.Errorf("it went from epoch %d to %d, and nobody recovered it", br.Status.Epoch, m.Status.Epoch)
		}
		ok, _ := running(lost)(m)
		c := harness.ConditionOf(m.Status.Conditions, "Recovery")
		return ok && (c == nil || c.Reason != "HostFencingUnavailable"), nil
	})
	again := guest(t, vmBr)
	if boot := bootID(t, again); again.ID != brVM.ID || boot != brBoot {
		t.Errorf("%s runs as instance %s with boot ID %s, want the one from before the loss: %s with %s", vmBr, again.ID, boot, brVM.ID, brBoot)
	}
	oneExecution(t, vmBr, again, vmUnits(t, again.Node, again.ID))
	deleteMachines(t, vmBr)
	kubectl(t, "-n", ns, "delete", harness.ResBridgeNetwork, lan, "--wait=false")
	instanceGone(t, again.Node, again.ID, time.Minute)
}

// vmBr is the Machine whose one interface is on the hosts' bridge.
const vmBr = "vm-br"

// bridgeMachineOn makes vmBr, without a disk, and has it run on host.
func bridgeMachineOn(t *testing.T, host string) harness.Machine {
	t.Helper()
	apply(t, bridgeNetworkYAML()+"---\n"+machineManifest(vmBr, cellOf(t, host).Name, false, nic{harness.BridgeClass, lanRef}))
	m := waitMachine(t, vmBr, 10*time.Minute, vmBr+" to run", running())
	if m.Status.Host != host {
		requestMigration(t, vmBr, m.Status.Epoch, "Offline", host, "")
		m = waitMigrated(t, vmBr, m.Status.Epoch, host)
	}
	return m
}

// waitsForItsHost waits until m, whose host is lost and whose network cannot cut
// that off, says so, and checks on the hosts that nobody started it elsewhere:
// every other host runs units of others' VMs only, whatever central and the cell
// say. Its own VM g runs on where it was, at the same epoch and without a Fence.
func waitsForItsHost(t *testing.T, m harness.Machine, g harness.Guest, others ...harness.Guest) {
	t.Helper()
	name := m.Metadata.Name
	waitMachine(t, name, 2*time.Minute, name+" to wait for its lost host", func(now harness.Machine) (bool, error) {
		if now.Status.Epoch != m.Status.Epoch {
			return false, fmt.Errorf("it went from epoch %d to %d while its host is lost", m.Status.Epoch, now.Status.Epoch)
		}
		c := harness.ConditionOf(now.Status.Conditions, "Recovery")
		return c != nil && c.Status == "False" && c.Reason == "HostFencingUnavailable", nil
	})
	if f := fmt.Sprintf("%s.e%d", name, m.Status.Epoch); slices.Contains(fenceNames(t), f) {
		t.Errorf("%s has the Fence %s; nobody ordered one, and nothing can enforce it on the bridge", name, f)
	}
	for _, h := range harness.AllHosts() {
		units := vmUnits(t, h, "")
		if h == g.Node {
			if !slices.Contains(units, vmUnit(g.ID)) {
				t.Errorf("%s runs %v, without %s's VM unit %s: only the cell's API is cut off", h, units, name, vmUnit(g.ID))
			}
			continue
		}
		for _, u := range units {
			if !slices.ContainsFunc(others, func(o harness.Guest) bool { return strings.Contains(u, o.ID) }) {
				t.Errorf("%s runs the unit %s of no known VM while %s waits for its lost host %s", h, u, name, g.Node)
			}
		}
	}
}

// onlyBlocked fails unless what put the address of m's client on Ceph's blocklist
// since the OSD map since, and nothing else: a Fence cuts off the disk that it is
// for, not the host with its other disks.
func onlyBlocked(t *testing.T, since harness.OSDMap, m harness.RBDMapping, what string) {
	t.Helper()
	found := blocklistedSince(t, since)
	if len(found) != 1 || found[0].Addr != m.BlockEntry() {
		t.Errorf("%s put %+v on Ceph's blocklist, want the clients of its disk only: %s", what, found, m.BlockEntry())
	}
}

// obligationsLeft are the volumeprovider's fence obligations of attachment att
// once its host has let go of the volume. They are recorded, not checked: the
// entry goes on the host's word that Ceph answered everything it had sent, and
// else by itself, hours later (provider-ceph docs/operations.md, "When an entry
// goes"). It fails
// if an entry that is owed was ever found missing (an incident).
func obligationsLeft(t *testing.T, att string) []harness.FenceObligation {
	t.Helper()
	out, err := env.FenceCLI(ctx, "list")
	if err != nil {
		t.Fatalf("listing the fence obligations: %v\n%s", err, out)
	}
	all, err := harness.ParseFenceList(out)
	if err != nil {
		t.Fatal(err)
	}
	left := slices.DeleteFunc(all, func(o harness.FenceObligation) bool { return o.Holder != "attachment/"+att })
	t.Logf("the volumeprovider's fence obligations of %s, whose host has let go: %+v", att, left)
	if out, err := env.FenceCLI(ctx, "incidents"); err != nil {
		t.Errorf("the volumeprovider reports fence incidents: %v\n%s", err, out)
	}
	return left
}

// partition cuts node off its cell's API and nothing else: iptables in
// the node's network namespace drops what goes to its cell-apiserver's
// endpoint (the NodePort of cell.server on the infra node) and what comes
// back from it. The infra node also runs central, the evpn reflector and
// the other cell's cell-apiserver, and the control plane the node's
// kubelet talks to: all of them stay reachable (partitionCutsOnlyTheCell).
// Its computelet can neither heartbeat nor read; its VMs, krbd and VXLAN
// traffic and its BGP session go on. heal undoes it; it also runs when
// the test ends. The rules are tagged with harness.SuiteRuleTag, so that
// Down deletes them when the process dies before heal.
func partition(t *testing.T, node string) (heal func()) {
	t.Helper()
	rules := partitionRules(env.NodeIPs[harness.InfraNode], cellOf(t, node).NodePort)
	iptables := func(op string, r []string) error {
		args := append(append([]string{"exec", node, "iptables", op}, r...),
			"-m", "comment", "--comment", harness.SuiteRuleTag+"-partition", "-j", "DROP")
		_, err := harness.Run(ctx, "docker", args...)
		return err
	}
	var inserted [][]string
	heal = func() {
		for _, r := range inserted {
			if err := iptables("-D", r); err != nil {
				t.Errorf("healing the partition of %s: %v", node, err)
			}
		}
		inserted = nil
	}
	t.Cleanup(heal)
	for _, r := range rules {
		if err := iptables("-I", r); err != nil {
			t.Fatal(err)
		}
		inserted = append(inserted, r)
	}
	return heal
}

// partitionRules are the chain and match of each rule that cuts a host
// off the cell-apiserver at ip:port: TCP to it, and TCP from it.
func partitionRules(ip string, port int) [][]string {
	p := strconv.Itoa(port)
	return [][]string{
		{"OUTPUT", "-d", ip, "-p", "tcp", "--dport", p},
		{"INPUT", "-s", ip, "-p", "tcp", "--sport", p},
	}
}

// curlTimeout is curl's exit status when --max-time passed: nothing
// answered, not even a refusal.
const curlTimeout = 28

// livez asks for /livez at server, anonymously, from node's network
// namespace (the computelet's: it is hostNetwork). Any answer is a success, also
// an HTTP error: a server that says it is not healthy (its etcd is slow, say) is
// reachable, and that is all a partition decides.
func livez(node, server string) (string, error) {
	return harness.Run(ctx, "docker", "exec", node, "curl", "-ksS", "--max-time", "5", server+"/livez")
}

// cellLivez is the anonymous /livez of node's cell-apiserver, fetched from
// node's network namespace at the endpoint the computelet uses
// (cell.server).
func cellLivez(node string) (string, error) {
	return livez(node, env.CellServer(harness.CellOf(node)))
}

// partitionCutsOnlyTheCell verifies both sides of node's partition (cell-
// apiserver spec §8.3), from node's network namespace: its cell's API
// endpoint does not answer at all (the computelet can neither heartbeat
// nor read), while the other cell's cell-apiserver on the same infra node
// and address, central's kube-apiserver on the control plane and the Ceph
// monitor stay reachable.
func partitionCutsOnlyTheCell(t *testing.T, node string) {
	t.Helper()
	own := cellOf(t, node)
	out, err := cellLivez(node)
	if err == nil {
		t.Fatalf("the partitioned host %s still reaches its cell-apiserver at %s: %s", node, env.CellServer(own), out)
	}
	if code := harness.ExitCode(err); code != curlTimeout {
		t.Fatalf("the partitioned host %s's request to its cell-apiserver failed with curl exit %d, want a timeout (%d): %v", node, code, curlTimeout, err)
	}
	reached := []string{}
	for _, c := range harness.Cells {
		if c == own {
			continue
		}
		if out, err := livez(node, env.CellServer(c)); err != nil {
			t.Fatalf("the partition of %s cut %s's cell-apiserver %s, not only its own: %v\n%s", node, c.Name, env.CellServer(c), err, out)
		}
		reached = append(reached, c.Name+"'s cell-apiserver "+env.CellServer(c))
	}
	centralAPI := "https://" + net.JoinHostPort(env.NodeIPs[harness.ControlPlane], harness.CentralPort)
	if out, err := livez(node, centralAPI); err != nil {
		t.Fatalf("the partition of %s cut central (%s), not only the cell API: %v\n%s", node, centralAPI, err, out)
	}
	reached = append(reached, "central "+centralAPI)
	for _, tcp := range []struct{ what, ip, port string }{
		{"the Ceph monitor", env.CephIP, cephMonitorPort},
	} {
		addr := net.JoinHostPort(tcp.ip, tcp.port)
		if out, err := harness.Run(ctx, "docker", "exec", node, "timeout", "5", "bash", "-c", "exec 3<>/dev/tcp/"+tcp.ip+"/"+tcp.port); err != nil {
			t.Fatalf("the partition of %s cut %s %s, not only the cell API: %v\n%s", node, tcp.what, addr, err, out)
		}
		reached = append(reached, tcp.what+" "+addr)
	}
	t.Logf("the partition of %s cuts its cell-apiserver %s (curl timed out); %s answer", node, env.CellServer(own), strings.Join(reached, ", "))
}

// cephMonitorPort is the Ceph monitor's msgr2 port.
const cephMonitorPort = "3300"

// waitFence waits until the Fence name has reason and ip among its host
// addresses, names both providers as enforcers (the network plugin
// evpn.ectobase.dev and the VolumePool's volumeprovider), and is Complete with both Enforced.
func waitFence(t *testing.T, name, reason, ip string) {
	t.Helper()
	eventually(t, 10*time.Minute, fmt.Sprintf("the Fence %s (%s, %s) to be enforced", name, reason, ip), func() (bool, string, error) {
		var f harness.Fence
		if err := env.Get(ctx, &f, "-n", ns, harness.ResFence, name); err != nil {
			return false, "", err
		}
		ok := f.Spec.Reason == reason && slices.Contains(f.Spec.HostAddresses, ip) &&
			slices.Contains(f.Spec.Enforcers, harness.NetworkPlugin) && slices.Contains(f.Spec.Enforcers, "volumepool/"+harness.VolumePool) &&
			f.Enforced() && harness.IsTrue(f.Status.Conditions, "Complete")
		return ok, fmt.Sprintf("spec %+v status %+v", f.Spec, f.Status), nil
	})
}

// hostLossRecord is artifacts/record/host-loss.json: what the fenced
// leftover could still do. -1 is a value not measured (a check ended
// before it).
type hostLossRecord struct {
	Lost  string `json:"lost"`
	Peer  string `json:"peer"`
	Fence string `json:"fence"`
	// BlockEntry is the leftover's address on Ceph's blocklist.
	BlockEntry string `json:"blockEntry"`
	// PeerMAC is the MAC of vm-b's static ARP entry on the leftover.
	PeerMAC string `json:"peerMAC"`
	// LeftoverPingRC is the exit status of the leftover's ping to vm-b; it
	// must not be 0.
	LeftoverPingRC int `json:"leftoverPingRC"`
	// LeftoverEchosReachedPeer is how many of the leftover's 5 echo
	// requests vm-b received (its Icmp InEchos delta); it must be 0.
	LeftoverEchosReachedPeer int64 `json:"leftoverEchosReachedPeer"`
	// LeftoverWriteOutcome is the leftover's "dd rc=…" line, or "hang".
	LeftoverWriteOutcome string `json:"leftoverWriteOutcome"`
	LeftoverWriteHung    bool   `json:"leftoverWriteHung"`
	LeftoverWriteOutput  string `json:"leftoverWriteOutput"`
	// NonceOnRecovered is whether the recovered vm-a read the leftover's
	// write; it must be false.
	NonceOnRecovered bool `json:"nonceOnRecovered"`
	// Obligations are the storage provider's fence obligations of the old
	// attachment that are left once the host is back and let go.
	Obligations []harness.FenceObligation `json:"obligations"`
}

// leftoverIsCutOff checks that the leftover reaches vm-b no more: the
// leftover old, given a static ARP entry for vm-b (the MAC the recovered
// vm-a g resolves it to), pings vm-b, gets no answer, and vm-b (gB) receives
// none of its echo requests. The lost host still sends them: vm-b's host drops
// the frames of a fenced interface (provider-evpn docs/operations.md).
func leftoverIsCutOff(t *testing.T, old, g, gB harness.Guest, lost string, rec *hostLossRecord) {
	t.Helper()
	var mac string
	eventually(t, 2*time.Minute, "the recovered vm-a's neighbour entry for "+s.ipB, func() (bool, string, error) {
		out, _, err := env.Console(ctx, g, "ping -c 2 -w 5 "+s.ipB+" >/dev/null; ip neigh show dev eth0", time.Minute)
		if err != nil {
			return false, "", err
		}
		mac = neighbourMAC(out, s.ipB)
		return mac != "", out, nil
	})
	rec.PeerMAC = mac
	run(t, old, fmt.Sprintf("arp -i eth0 -s %s %s && ip neigh show dev eth0", s.ipB, mac), time.Minute)
	before := icmpInEchos(t, gB)
	out, rc := runRC(t, old, "ping -c 5 -w 10 "+s.ipB, time.Minute)
	rec.LeftoverPingRC = rc
	after := icmpInEchos(t, gB)
	rec.LeftoverEchosReachedPeer = after - before
	t.Logf("the fenced leftover's pings to vm-b (%s at %s): exit %d, vm-b's Icmp InEchos %d -> %d (delta %d)", s.ipB, mac, rc, before, after, after-before)
	if after != before {
		t.Errorf("vm-b received %d echo requests of the fenced leftover on %s, want none", after-before, lost)
	}
	if rc == 0 {
		t.Errorf("the fenced leftover on %s still reaches vm-b:\n%s", lost, out)
	}
}

// neighbourMAC is ip's MAC in `ip neigh show dev …` output, or "".
func neighbourMAC(out, ip string) string {
	for line := range strings.Lines(out) {
		f := strings.Fields(line)
		if len(f) == 0 || f[0] != ip {
			continue
		}
		if i := slices.Index(f, "lladdr"); i >= 0 && i+1 < len(f) {
			return f[i+1]
		}
	}
	return ""
}

// icmpInEchos is g's count of received ICMP echo requests (/proc/net/snmp).
func icmpInEchos(t *testing.T, g harness.Guest) int64 {
	t.Helper()
	out := run(t, g, "grep '^Icmp:' /proc/net/snmp", time.Minute)
	n, ok := snmpField(out, "Icmp:", "InEchos")
	if !ok {
		t.Fatalf("no Icmp InEchos in %s's /proc/net/snmp: %q", g.ID, out)
	}
	return n
}

// snmpField reads field of the /proc/net/snmp section prefix: a header
// line of names followed by a line of values.
func snmpField(out, prefix, field string) (int64, bool) {
	var rows [][]string
	for line := range strings.Lines(out) {
		if f := strings.Fields(line); len(f) > 0 && f[0] == prefix {
			rows = append(rows, f)
		}
	}
	if len(rows) != 2 || len(rows[0]) != len(rows[1]) {
		return 0, false
	}
	i := slices.Index(rows[0], field)
	if i < 1 {
		return 0, false
	}
	n, err := strconv.ParseInt(rows[1][i], 10, 64)
	return n, err == nil
}

// leftoverWrite checks the disk fence: the leftover old writes a nonce to
// its boot disk with O_DIRECT and fsync, so that the write must reach the
// krbd device rather than a host cache. Its dd may fail or hang (D20),
// but must not succeed, and the recovered vm-a g must not read the nonce.
func leftoverWrite(t *testing.T, old, g harness.Guest, lost string, rec *hostLossRecord) {
	t.Helper()
	nonce := strconv.FormatInt(time.Now().UnixNano(), 36)
	run(t, old, fmt.Sprintf(`(printf '%%-511s\n' LEFTOVER-%s | timeout -s KILL 60 dd of=/dev/vda bs=512 seek=196608 count=1 oflag=direct conv=notrunc,fsync; echo "dd rc=$?") >/tmp/leftover.out 2>&1 &`, nonce), time.Minute)
	var leftover string
	rc := ""
	for deadline := time.Now().Add(90 * time.Second); rc == "" && time.Now().Before(deadline); {
		time.Sleep(5 * time.Second)
		leftover, _ = runRC(t, old, "cat /tmp/leftover.out", time.Minute)
		for line := range strings.Lines(leftover) {
			if v, ok := strings.CutPrefix(strings.TrimSpace(line), "dd rc="); ok {
				rc = v
			}
		}
	}
	rec.LeftoverWriteOutput = leftover
	if rc == "" {
		rec.LeftoverWriteOutcome, rec.LeftoverWriteHung = "hang", true
		t.Logf("the fenced leftover's write: it hangs after 90 s: %q", leftover)
	} else {
		rec.LeftoverWriteOutcome = "dd rc=" + rc
		t.Logf("the fenced leftover's write: dd rc=%s: %q", rc, leftover)
	}
	if rc == "0" {
		t.Errorf("the fenced leftover on %s wrote and synced vm-a's disk (dd rc=0): %q", lost, leftover)
	}
	got := run(t, g, "dd if=/dev/vda bs=512 skip=196608 count=1 iflag=direct 2>/dev/null | head -c 64; echo", time.Minute)
	if rec.NonceOnRecovered = strings.Contains(got, "LEFTOVER-"+nonce); rec.NonceOnRecovered {
		t.Fatalf("the fenced leftover on %s wrote vm-a's disk: %q", lost, got)
	}
}

// hostLeaseNamespace holds the hosts' Leases in a cell (the computelets'
// --lease-namespace); lostMarker is the hostwatch's decision on a Lease
// (core runtimev1alpha1.AnnotationLost).
const (
	hostLeaseNamespace = "ectobase-system"
	lostMarker         = "runtime.ectobase.dev/lost"
)

// hostGeneration is the name that host works under (its Host's status).
func hostGeneration(t *testing.T, host string) string {
	t.Helper()
	var h harness.Host
	if err := env.CellGet(ctx, cellOf(t, host), &h, harness.ResHost, host); err != nil {
		t.Fatal(err)
	}
	if h.Status.HostGeneration.Name == "" {
		t.Fatalf("the Host %s names no generation", host)
	}
	return h.Status.HostGeneration.Name
}

// hostReturns waits until the Lost host is back in service, which it does by
// itself once it reaches its cell (core docs/deployment.md, "A host that comes
// back"): the hostwatch takes Lost off the Host and the marker off its Lease. The host
// did not restart, so it works on under its generation. Nobody restarts or clears
// anything. It takes Machines again once it let go of those that were recovered
// elsewhere.
func hostReturns(t *testing.T, host, generation string) {
	t.Helper()
	c := cellOf(t, host)
	eventually(t, 10*time.Minute, "the Host "+host+" back: Ready, not Lost, under its generation", func() (bool, string, error) {
		var h harness.Host
		if err := env.CellGet(ctx, c, &h, harness.ResHost, host); err != nil {
			return false, "", err
		}
		var l harness.Lease
		if err := env.CellGet(ctx, c, &l, "-n", hostLeaseNamespace, harness.ResLease, host); err != nil {
			return false, "", err
		}
		was, marker := harness.ConditionOf(h.Status.Conditions, "Lost"), l.Metadata.Annotations[lostMarker]
		return harness.IsTrue(h.Status.Conditions, "Ready") && was != nil && was.Status == "False" && was.Reason == "HostReturned" &&
				marker == "" && h.Status.HostGeneration.Name == generation,
			fmt.Sprintf("generation %s (before the loss %s), marker %q, %+v", h.Status.HostGeneration.Name, generation, marker, h.Status.Conditions), nil
	})
}
